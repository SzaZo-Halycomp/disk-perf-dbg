// Package web holds the UI files (index.html, js, css, vendor). They are
// compiled into the binary, so the UI works on a LAN with no internet.
package web

import "embed"

//go:embed index.html mark.html css js vendor
var Files embed.FS
