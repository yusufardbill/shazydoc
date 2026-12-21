// Package web embeds the static frontend. Run `npm run build` first so
// web/dist holds the bundled JS and fonts.
package web

import "embed"

//go:embed index.html share.html privacy.html terms.html og.png mermaid-frame.html favicon.svg robots.txt theme-init.js styles all:dist
var FS embed.FS
