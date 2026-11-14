// Package web embeds the built web panel (web/dist, produced by `npm run build`).
package web

import "embed"

// Dist holds the compiled panel. When the panel has not been built, it only
// contains a placeholder and the server answers with a plain-text notice.
//
//go:embed all:dist
var Dist embed.FS
