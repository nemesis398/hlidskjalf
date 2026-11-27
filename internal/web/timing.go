package web

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
)

// keepTimings is how many browser timings are kept per path.
const keepTimings = 500

// maxTiming bounds a plausible timing in milliseconds; anything outside
// 0..maxTiming is refused.
const maxTiming = 600_000

// timings keeps the last keepTimings navigation timings of each page path,
// as posted by timing.js. Only the paths it was built with are kept, so a
// client cannot grow it.
type timings struct {
	mu    sync.Mutex
	paths []string // in the order given
	rings map[string]*ring
}

// ring is one path's timings: responseStart, domContentLoadedEventEnd and
// loadEventEnd, in ms.
type ring struct {
	v    [keepTimings][3]float64
	n    int
	next int
}

func newTimings(paths ...string) *timings {
	t := &timings{paths: paths, rings: make(map[string]*ring, len(paths))}
	for _, p := range paths {
		t.rings[p] = new(ring)
	}
	return t
}

type timingPost struct {
	Path                     string  `json:"path"`
	ResponseStart            float64 `json:"responseStart"`
	DOMContentLoadedEventEnd float64 `json:"domContentLoadedEventEnd"`
	LoadEventEnd             float64 `json:"loadEventEnd"`
}

// serve takes one POST /ui/timing.
func (t *timings) serve(w http.ResponseWriter, r *http.Request) {
	var p timingPost
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&p); err != nil {
		http.Error(w, "bad timing", http.StatusBadRequest)
		return
	}
	vals := [3]float64{p.ResponseStart, p.DOMContentLoadedEventEnd, p.LoadEventEnd}
	for _, v := range vals {
		if math.IsNaN(v) || v < 0 || v > maxTiming {
			http.Error(w, "bad timing", http.StatusBadRequest)
			return
		}
	}
	if !t.add(p.Path, vals) {
		http.Error(w, "unknown path", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (t *timings) add(path string, vals [3]float64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	rg := t.rings[path]
	if rg == nil {
		return false
	}
	rg.v[rg.next] = vals
	rg.next = (rg.next + 1) % keepTimings
	rg.n = min(rg.n+1, keepTimings)
	return true
}

// timingRow is one path on /status: the count, then p50 and p95 of each of
// the three timings, in whole ms.
type timingRow struct {
	Path   string
	N      int
	Values []string
}

func (t *timings) rows() []timingRow {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []timingRow
	col := make([]float64, 0, keepTimings)
	for _, p := range t.paths {
		rg := t.rings[p]
		if rg.n == 0 {
			continue
		}
		row := timingRow{Path: p, N: rg.n}
		for k := range 3 {
			col = col[:0]
			for i := range rg.n {
				col = append(col, rg.v[i][k])
			}
			slices.Sort(col)
			row.Values = append(row.Values, ms(rank(col, 0.50)), ms(rank(col, 0.95)))
		}
		out = append(out, row)
	}
	return out
}

// rank is the nearest-rank percentile q of sorted, non-empty vals.
func rank(vals []float64, q float64) float64 {
	i := int(math.Ceil(q*float64(len(vals)))) - 1
	return vals[min(max(i, 0), len(vals)-1)]
}

func ms(v float64) string {
	return strconv.FormatFloat(v, 'f', 0, 64)
}
