package web

import (
	"io/fs"
	"testing"
)

// Every page and file the server links to must be in the embed list, or it
// 404s in the built binary while tests with a fake FS still pass.
func TestEmbeddedFiles(t *testing.T) {
	for _, p := range []string{"index.html", "share.html", "privacy.html", "terms.html", "og.png", "favicon.svg", "robots.txt", "theme-init.js", "mermaid-frame.html", "styles/share.css"} {
		if _, err := fs.Stat(FS, p); err != nil {
			t.Errorf("%s is not embedded: %v", p, err)
		}
	}
}
