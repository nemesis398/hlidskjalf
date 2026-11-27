// Package chart draws small inline SVG graphs for server-rendered pages.
package chart

import (
	"html/template"
	"strconv"

	"github.com/nemesis398/hlidskjalf/internal/state"
)

// The ravnix colours of a sparkline: a Subtext0 line over a Surface0 fill,
// and a Surface1 dashed baseline when there is nothing to draw.
const (
	lineColor  = "#a6adc8"
	fillColor  = "#313244"
	emptyColor = "#45475a"
)

// Sparkline draws points (values in percent, 0 to 100) as an inline <svg> of
// exactly w by h pixels, spaced evenly by index, oldest left. Values outside
// 0..100 are clamped. Fewer than two points draw a dashed baseline.
func Sparkline(points []state.Point, w, h int) template.HTML {
	w, h = max(w, 1), max(h, 1)
	b := make([]byte, 0, 160+len(points)*24)
	b = append(b, `<svg class="spark" width="`...)
	b = strconv.AppendInt(b, int64(w), 10)
	b = append(b, `" height="`...)
	b = strconv.AppendInt(b, int64(h), 10)
	b = append(b, `" viewBox="0 0 `...)
	b = strconv.AppendInt(b, int64(w), 10)
	b = append(b, ' ')
	b = strconv.AppendInt(b, int64(h), 10)
	b = append(b, `" aria-hidden="true">`...)

	if len(points) < 2 {
		y := float64(h) - 0.5
		b = append(b, `<line x1="0" y1="`...)
		b = appendCoord(b, y)
		b = append(b, `" x2="`...)
		b = strconv.AppendInt(b, int64(w), 10)
		b = append(b, `" y2="`...)
		b = appendCoord(b, y)
		b = append(b, `" stroke="`+emptyColor+`" stroke-dasharray="2 3"/></svg>`...)
		return template.HTML(b)
	}

	// The line keeps half a pixel inside the box so a 1 px stroke is whole.
	step := float64(w) / float64(len(points)-1)
	top, span := 0.5, float64(h)-1
	pts := make([]byte, 0, len(points)*12)
	for i, p := range points {
		v := min(max(p.V, 0), 100)
		if i > 0 {
			pts = append(pts, ' ')
		}
		pts = appendCoord(pts, float64(i)*step)
		pts = append(pts, ',')
		pts = appendCoord(pts, top+span*(1-v/100))
	}

	b = append(b, `<polygon points="0,`...)
	b = strconv.AppendInt(b, int64(h), 10)
	b = append(b, ' ')
	b = append(b, pts...)
	b = append(b, ' ')
	b = strconv.AppendInt(b, int64(w), 10)
	b = append(b, ',')
	b = strconv.AppendInt(b, int64(h), 10)
	b = append(b, `" fill="`+fillColor+`"/><polyline points="`...)
	b = append(b, pts...)
	b = append(b, `" fill="none" stroke="`+lineColor+`" stroke-width="1"/></svg>`...)
	return template.HTML(b)
}

func appendCoord(b []byte, f float64) []byte {
	return strconv.AppendFloat(b, f, 'f', 1, 64)
}
