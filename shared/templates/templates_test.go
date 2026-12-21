package templates

import (
	"strings"
	"testing"
)

func TestTemplates(t *testing.T) {
	list := List()
	if len(list) != 8 {
		t.Fatalf("got %d templates", len(list))
	}
	seen := map[string]bool{}
	for _, l := range list {
		if l.Body != "" || l.Name == "" || l.Description == "" || l.Guide == "" || seen[l.ID] {
			t.Fatalf("bad list entry %+v", l)
		}
		seen[l.ID] = true
		g, ok := Get(l.ID)
		if !ok || !strings.HasPrefix(g.Body, "---\ntemplate: "+l.ID+"\n---\n# ") {
			t.Fatalf("%s: body must start with its frontmatter and a heading", l.ID)
		}
	}
	if _, ok := Get("nope"); ok {
		t.Fatal("unknown id found")
	}
}
