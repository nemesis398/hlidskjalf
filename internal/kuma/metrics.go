package kuma

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Metric names of the Uptime Kuma Prometheus exporter we read.
const (
	metricStatus   = "monitor_status"
	metricResp     = "monitor_response_time"
	metricUptime   = "monitor_uptime_ratio"
	uptimeWindow1d = "1d"
)

// MonitorMetric holds the metrics of one monitor.
type MonitorMetric struct {
	// ID is the monitor id, taken from the monitor_id label.
	ID int
	// Name is the monitor name, taken from the monitor_name label.
	Name string
	// Type is the monitor type, taken from the monitor_type label.
	Type string
	// Status is the value of monitor_status.
	Status int
	// ResponseMS is the value of monitor_response_time. It is -1 for push
	// monitors.
	ResponseMS float64
	// Uptime1d is the value of monitor_uptime_ratio with window "1d".
	Uptime1d float64
	// HasUptime tells whether the uptime series exists for the monitor.
	HasUptime bool
}

// Metrics reads the Prometheus metrics of the instance. The endpoint needs
// HTTP Basic auth with an empty user name and the API key as the password.
func (c *Client) Metrics(ctx context.Context) ([]MonitorMetric, error) {
	const path = "/metrics"
	if c.apiKey == "" {
		return nil, fmt.Errorf("kuma: %s without an API key answers 401", path)
	}

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("kuma: build request for %s: %w", path, err)
	}
	req.SetBasicAuth("", c.apiKey)

	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kuma: request %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("kuma: %s answered %d", path, resp.StatusCode)
	}

	metrics, err := parseMetrics(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("kuma: parse %s: %w", path, err)
	}
	return metrics, nil
}

// parseMetrics reads the Prometheus text format and returns one entry per
// monitor that has a monitor_status line, sorted by monitor id.
func parseMetrics(r io.Reader) ([]MonitorMetric, error) {
	byID := make(map[int]*MonitorMetric)
	hasStatus := make(map[int]bool)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, value, ok := splitSample(line)
		if !ok {
			continue
		}
		switch name {
		case metricStatus, metricResp, metricUptime:
		default:
			continue
		}

		id, err := strconv.Atoi(labels["monitor_id"])
		if err != nil {
			continue
		}
		entry, ok := byID[id]
		if !ok {
			entry = &MonitorMetric{
				ID:   id,
				Name: labels["monitor_name"],
				Type: labels["monitor_type"],
			}
			byID[id] = entry
		}

		switch name {
		case metricStatus:
			status, err := strconv.Atoi(value)
			if err != nil {
				continue
			}
			entry.Status = status
			hasStatus[id] = true
		case metricResp:
			response, err := strconv.ParseFloat(value, 64)
			if err != nil {
				continue
			}
			entry.ResponseMS = response
		case metricUptime:
			if labels["window"] != uptimeWindow1d {
				continue
			}
			ratio, err := strconv.ParseFloat(value, 64)
			if err != nil {
				continue
			}
			entry.Uptime1d = ratio
			entry.HasUptime = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}

	out := make([]MonitorMetric, 0, len(byID))
	for id, entry := range byID {
		if !hasStatus[id] {
			continue
		}
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// splitSample splits one sample line into the metric name, its labels and
// its value. It reports false for a line it cannot read.
func splitSample(line string) (string, map[string]string, string, bool) {
	open := strings.IndexByte(line, '{')
	if open < 0 {
		return "", nil, "", false
	}
	end, ok := endOfLabels(line, open)
	if !ok {
		return "", nil, "", false
	}
	name := strings.TrimSpace(line[:open])
	labels, ok := parseLabels(line[open+1 : end])
	if !ok {
		return "", nil, "", false
	}
	rest := strings.TrimSpace(line[end+1:])
	if rest == "" {
		return "", nil, "", false
	}
	value, _, _ := strings.Cut(rest, " ")
	return name, labels, value, true
}

// endOfLabels returns the index of the brace closing the label set that
// starts at open. A brace inside a quoted label value does not close it.
func endOfLabels(line string, open int) (int, bool) {
	quoted := false
	for i := open + 1; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if quoted {
				i++
			}
		case '"':
			quoted = !quoted
		case '}':
			if !quoted {
				return i, true
			}
		}
	}
	return 0, false
}

// parseLabels reads a Prometheus label set without the braces. Label values
// are quoted and may hold escaped quotes and backslashes.
func parseLabels(s string) (map[string]string, bool) {
	labels := make(map[string]string)
	for {
		s = strings.TrimSpace(s)
		if s == "" {
			return labels, true
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return nil, false
		}
		name := strings.TrimSpace(s[:eq])
		s = s[eq+1:]
		if name == "" {
			return nil, false
		}
		value, rest, ok := cutQuoted(s)
		if !ok {
			return nil, false
		}
		labels[name] = value
		s = strings.TrimSpace(rest)
		if s == "" {
			return labels, true
		}
		if s[0] != ',' {
			return nil, false
		}
		s = s[1:]
	}
}

// cutQuoted reads a quoted label value from the head of s and returns the
// value and the rest of the string.
func cutQuoted(s string) (string, string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s[0] != '"' {
		return "", "", false
	}
	var value strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 >= len(s) {
				return "", "", false
			}
			i++
			switch s[i] {
			case 'n':
				value.WriteByte('\n')
			case 't':
				value.WriteByte('\t')
			default:
				value.WriteByte(s[i])
			}
		case '"':
			return value.String(), s[i+1:], true
		default:
			value.WriteByte(s[i])
		}
	}
	return "", "", false
}
