// Package beszel is a read-only client for a Beszel hub, which is PocketBase.
package beszel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// requestTimeout bounds a single request to the hub.
const requestTimeout = 10 * time.Second

// perPage is the page size used for every list request.
const perPage = 500

// ErrNoSystems means the hub answered without systems. An expired token is
// answered with a 200 and no items, so an empty list means "failed".
var ErrNoSystems = errors.New("beszel: no systems")

// Client reads from a Beszel hub.
type Client struct {
	baseURL string
	token   string
	hc      *http.Client
}

// New returns a client for the hub at baseURL. A nil hc means
// http.DefaultClient.
func New(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		hc:      hc,
	}
}

// Systems lists the monitored systems of the hub.
func (c *Client) Systems(ctx context.Context) ([]System, error) {
	var answer struct {
		Items []rawSystem `json:"items"`
	}
	if err := c.get(ctx, "systems", nil, &answer); err != nil {
		return nil, err
	}
	if len(answer.Items) == 0 {
		return nil, ErrNoSystems
	}
	systems := make([]System, 0, len(answer.Items))
	for _, item := range answer.Items {
		systems = append(systems, item.system())
	}
	return systems, nil
}

// Stats lists the system stats of the given type recorded since since.
func (c *Client) Stats(ctx context.Context, typ string, since time.Time) ([]StatRecord, error) {
	var records []StatRecord
	err := c.paged(ctx, "system_stats", typeFilter(typ, since), func(raw []json.RawMessage) error {
		for _, item := range raw {
			var rec rawStatRecord
			if err := json.Unmarshal(item, &rec); err != nil {
				return fmt.Errorf("beszel: stat record: %w", err)
			}
			out, err := rec.record()
			if err != nil {
				return err
			}
			records = append(records, out)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

// ContainerStats lists the container stats of the given type recorded since since.
func (c *Client) ContainerStats(ctx context.Context, typ string, since time.Time) ([]ContainerRecord, error) {
	var records []ContainerRecord
	err := c.paged(ctx, "container_stats", typeFilter(typ, since), func(raw []json.RawMessage) error {
		for _, item := range raw {
			var rec rawContainerRecord
			if err := json.Unmarshal(item, &rec); err != nil {
				return fmt.Errorf("beszel: container record: %w", err)
			}
			out, err := rec.record()
			if err != nil {
				return err
			}
			records = append(records, out)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

// Alerts lists the configured monitors of the hub.
func (c *Client) Alerts(ctx context.Context) ([]Alert, error) {
	var answer struct {
		Items []rawAlert `json:"items"`
	}
	if err := c.get(ctx, "alerts", nil, &answer); err != nil {
		return nil, err
	}
	alerts := make([]Alert, 0, len(answer.Items))
	for _, item := range answer.Items {
		alerts = append(alerts, Alert{
			ID:        item.ID,
			SystemID:  item.System,
			Name:      item.Name,
			Min:       item.Min,
			Value:     item.Value,
			Triggered: item.Triggered,
		})
	}
	return alerts, nil
}

// AlertsHistory lists the alert events recorded since since.
func (c *Client) AlertsHistory(ctx context.Context, since time.Time) ([]AlertEvent, error) {
	var events []AlertEvent
	err := c.paged(ctx, "alerts_history", createdFilter(since), func(raw []json.RawMessage) error {
		for _, item := range raw {
			var rec rawAlertEvent
			if err := json.Unmarshal(item, &rec); err != nil {
				return fmt.Errorf("beszel: alert event: %w", err)
			}
			out, err := rec.event()
			if err != nil {
				return err
			}
			events = append(events, out)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

// TokenExpiry reads the expiry claim of a hub token without verifying its
// signature.
func TokenExpiry(token string) (time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, fmt.Errorf("beszel: token has %d parts, want 3", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("beszel: token payload: %w", err)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, fmt.Errorf("beszel: token claims: %w", err)
	}
	if claims.Exp == 0 {
		return time.Time{}, errors.New("beszel: token has no exp claim")
	}
	return time.Unix(claims.Exp, 0).UTC(), nil
}

// paged walks every page of a collection and hands the raw items to fn.
func (c *Client) paged(ctx context.Context, collection string, filter string, fn func([]json.RawMessage) error) error {
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("page", strconv.Itoa(page))
		query.Set("perPage", strconv.Itoa(perPage))
		query.Set("sort", "created")
		if filter != "" {
			query.Set("filter", filter)
		}
		var answer struct {
			Items      []json.RawMessage `json:"items"`
			Page       int               `json:"page"`
			TotalPages int               `json:"totalPages"`
		}
		if err := c.get(ctx, collection, query, &answer); err != nil {
			return err
		}
		if err := fn(answer.Items); err != nil {
			return err
		}
		if page >= answer.TotalPages {
			return nil
		}
	}
}

// get performs one request against the hub and decodes the answer into out.
func (c *Client) get(ctx context.Context, collection string, query url.Values, out any) error {
	if query == nil {
		query = url.Values{}
	}
	query.Set("perPage", strconv.Itoa(perPage))

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	endpoint := c.baseURL + "/api/collections/" + collection + "/records"
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("beszel: build request for %s: %w", collection, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("beszel: request %s: %w", collection, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("beszel: %s answered %d", collection, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("beszel: decode %s: %w", collection, err)
	}
	return nil
}

// typeFilter is the PocketBase filter for stats of a type recorded since a time.
func typeFilter(typ string, since time.Time) string {
	return fmt.Sprintf("(type='%s' && created>'%s')", typ, pbTime(since))
}

// createdFilter is the PocketBase filter for rows recorded since a time.
func createdFilter(since time.Time) string {
	return fmt.Sprintf("(created>'%s')", pbTime(since))
}

// pbTime formats a time the way PocketBase writes timestamps.
func pbTime(t time.Time) string {
	return t.UTC().Format(pbTimeLayout)
}
