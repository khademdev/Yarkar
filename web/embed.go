// Package web embeds the Yarkar browser UI assets. There is no build step:
// the HTML, CSS, JavaScript, and favicon are served as-is by internal/server.
package web

import "embed"

// FS holds index.html, app.js, style.css, and favicon.ico.
//
//go:embed index.html app.js style.css favicon.ico
var FS embed.FS
