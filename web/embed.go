package web

import "embed"

// DistFS embeds the built frontend static assets under dist/.
//
//go:embed all:dist
var DistFS embed.FS
