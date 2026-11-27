// Package kuma is a read-only client for Uptime Kuma 2.5. It reads status
// pages, heartbeats and the Prometheus metrics of an instance.
package kuma

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// requestTimeout bounds a single request to the instance.
const requestTimeout = 10 * time.Second

// beatTimeLayout is the timestamp layout Uptime Kuma writes heartbeats in.
// The timestamps carry no zone, they are UTC.
const beatTimeLayout = "2006-01-02 15:04:05"

// Client reads from an Uptime Kuma instance.
type Client struct {
	baseURL string
	apiKey  string
	hc      *http.Client
}

// New returns a client for the instance at baseURL. A nil hc means
// http.DefaultClient.
func New(baseURL string, hc *http.Client) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		hc:      hc,
	}
}

// WithAPIKey returns a copy of the client that carries the given API key.
// The key is needed for the metrics endpoint only.
func (c *Client) WithAPIKey(key string) *Client {
	clone := *c
	clone.apiKey = key
	return &clone
}

// Page is a public status page with its groups.
type Page struct {
	Groups []Group
}

// Group is a group of monitors on a status page.
type Group struct {
	Name     string
	Monitors []Monitor
}

// Monitor is one monitored target on a status page.
type Monitor struct {
	ID   int
	Name string
	Type string
}

// Beats are the recent heartbeats of every monitor of a status page.
type Beats struct {
	// ByMonitor holds the beats of each monitor.
	ByMonitor map[int][]Beat
	// Uptime24 holds the uptime ratio of the last 24 hours of each monitor.
	Uptime24 map[int]float64
}

// Beat is one heartbeat of a monitor.
type Beat struct {
	// Status is 0 down, 1 up, 2 pending, 3 maintenance.
	Status int
	Time   time.Time
	Msg    string
	Ping   float64
}

// StatusPage reads the status page with the given slug. The endpoint is
// public, no API key is needed.
func (c *Client) StatusPage(ctx context.Context, slug string) (Page, error) {
	var answer struct {
		PublicGroupList []struct {
			Name        string `json:"name"`
			MonitorList []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"monitorList"`
		} `json:"publicGroupList"`
	}
	path := "/api/status-page/" + url.PathEscape(slug)
	if err := c.get(ctx, path, &answer); err != nil {
		return Page{}, err
	}

	page := Page{Groups: make([]Group, 0, len(answer.PublicGroupList))}
	for _, raw := range answer.PublicGroupList {
		group := Group{
			Name:     raw.Name,
			Monitors: make([]Monitor, 0, len(raw.MonitorList)),
		}
		for _, item := range raw.MonitorList {
			group.Monitors = append(group.Monitors, Monitor{
				ID:   item.ID,
				Name: item.Name,
				Type: item.Type,
			})
		}
		page.Groups = append(page.Groups, group)
	}
	return page, nil
}

// Heartbeats reads the heartbeats of the status page with the given slug. The
// endpoint is public, no API key is needed.
func (c *Client) Heartbeats(ctx context.Context, slug string) (Beats, error) {
	var answer struct {
		HeartbeatList map[string][]struct {
			Status int      `json:"status"`
			Time   string   `json:"time"`
			Msg    string   `json:"msg"`
			Ping   *float64 `json:"ping"`
		} `json:"heartbeatList"`
		UptimeList map[string]float64 `json:"uptimeList"`
	}
	path := "/api/status-page/heartbeat/" + url.PathEscape(slug)
	if err := c.get(ctx, path, &answer); err != nil {
		return Beats{}, err
	}

	beats := Beats{
		ByMonitor: make(map[int][]Beat, len(answer.HeartbeatList)),
		Uptime24:  make(map[int]float64, len(answer.UptimeList)),
	}
	for key, list := range answer.HeartbeatList {
		id, err := strconv.Atoi(key)
		if err != nil {
			return Beats{}, fmt.Errorf("kuma: heartbeat list holds a bad monitor id %q: %w", key, err)
		}
		out := make([]Beat, 0, len(list))
		for _, raw := range list {
			when, err := time.ParseInLocation(beatTimeLayout, raw.Time, time.UTC)
			if err != nil {
				return Beats{}, fmt.Errorf("kuma: heartbeat time %q: %w", raw.Time, err)
			}
			beat := Beat{
				Status: raw.Status,
				Time:   when,
				Msg:    raw.Msg,
			}
			if raw.Ping != nil {
				beat.Ping = *raw.Ping
			}
			out = append(out, beat)
		}
		beats.ByMonitor[id] = out
	}

	for key, ratio := range answer.UptimeList {
		monitor, window, ok := strings.Cut(key, "_")
		if !ok || window != "24" {
			continue
		}
		id, err := strconv.Atoi(monitor)
		if err != nil {
			return Beats{}, fmt.Errorf("kuma: uptime list holds a bad monitor id %q: %w", key, err)
		}
		beats.Uptime24[id] = ratio
	}
	return beats, nil
}

// get performs one GET request against the instance and decodes the JSON
// answer into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.read(ctx, path, "", func(body io.Reader) error {
		if err := json.NewDecoder(body).Decode(out); err != nil {
			return fmt.Errorf("kuma: decode %s: %w", path, err)
		}
		return nil
	})
}

// read performs one GET request against the instance and hands the body of a
// 2xx answer to parse. A non-empty apiKey is sent as HTTP Basic auth with an
// empty user name.
func (c *Client) read(ctx context.Context, path, apiKey string, parse func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("kuma: build request for %s: %w", path, err)
	}
	if apiKey != "" {
		req.SetBasicAuth("", apiKey)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("kuma: request %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("kuma: %s answered %d", path, resp.StatusCode)
	}
	return parse(resp.Body)
}
