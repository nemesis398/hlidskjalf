package chart

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nemesis398/hlidskjalf/internal/state"
)

func series(vals ...float64) []state.Point {
	t0 := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	out := make([]state.Point, len(vals))
	for i, v := range vals {
		out[i] = state.Point{T: t0.Add(time.Duration(i) * 20 * time.Minute), V: v}
	}
	return out
}

var sizeRE = regexp.MustCompile(`^<svg [^>]*width="(\d+)" height="(\d+)" viewBox="0 0 (\d+) (\d+)"`)

func TestSparklineFixedSize(t *testing.T) {
	cases := [][]state.Point{nil, series(5), series(0, 100), series(-20, 50, 250, 100, 0), series(make([]float64, 72)...)}
	for _, pts := range cases {
		for _, wh := range [][2]int{{190, 22}, {60, 10}} {
			got := string(Sparkline(pts, wh[0], wh[1]))
			m := sizeRE.FindStringSubmatch(got)
			if m == nil {
				t.Fatalf("%d points: no sized svg: %s", len(pts), got)
			}
			w, h := itoa(wh[0]), itoa(wh[1])
			if m[1] != w || m[2] != h || m[3] != w || m[4] != h {
				t.Errorf("%d points at %dx%d: got %v", len(pts), wh[0], wh[1], m[1:])
			}
			if strings.Contains(got, "<script") {
				t.Errorf("sparkline holds a script")
			}
			for _, c := range coordRE.FindAllStringSubmatch(got, -1) {
				x, y := atof(c[1]), atof(c[2])
				if x < 0 || x > float64(wh[0]) || y < 0 || y > float64(wh[1]) {
					t.Errorf("%d points: coordinate %s,%s outside %dx%d", len(pts), c[1], c[2], wh[0], wh[1])
				}
			}
		}
	}
}

func TestSparklineColors(t *testing.T) {
	got := string(Sparkline(series(1, 2, 3), 190, 22))
	if !strings.Contains(got, `<polyline`) || !strings.Contains(got, `stroke="#a6adc8"`) {
		t.Errorf("no Subtext0 polyline: %s", got)
	}
	if !strings.Contains(got, `<polygon`) || !strings.Contains(got, `fill="#313244"`) {
		t.Errorf("no Surface0 fill: %s", got)
	}
}

var coordRE = regexp.MustCompile(`(-?[\d.]+),(-?[\d.]+)`)

func itoa(i int) string { return strconv.Itoa(i) }

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}
