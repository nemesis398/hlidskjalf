// Package web holds the hub's templates and static files, embedded into the
// binary.
package web

import "embed"

// FS holds templates/*.html and static/ (style.css, timing.js, font/).
//
//go:embed templates static
var FS embed.FS
