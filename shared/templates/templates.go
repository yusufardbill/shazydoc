// Package templates holds Shazydoc's built-in note templates: index.json
// lists them, and each one's note text is <id>.md. The web app bundles the
// same files, so the editor and the MCP servers offer the same set.
package templates

import (
	"embed"
	"encoding/json"
	"fmt"
)

//go:embed index.json *.md
var files embed.FS

// Template is one built-in template. Guide tells an AI agent how to fill it.
type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// When describes, in the user's own situation, when the template fits,
	// so an agent can pick it for someone who doesn't know its name.
	When  string `json:"when"`
	Guide string `json:"guide"`
	// Pack groups templates meant to be used together, in order ("spec" is
	// the Spec before code pack); empty for a standalone template.
	Pack string `json:"pack,omitempty"`
	Body string `json:"body,omitempty"`
}

var all []Template

func init() {
	raw, err := files.ReadFile("index.json")
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		panic(fmt.Sprintf("templates/index.json: %v", err))
	}
	for i, t := range all {
		b, err := files.ReadFile(t.ID + ".md")
		if err != nil {
			panic(fmt.Sprintf("templates: %s.md: %v", t.ID, err))
		}
		all[i].Body = string(b)
	}
}

// List returns every template without its body.
func List() []Template {
	out := make([]Template, len(all))
	for i, t := range all {
		t.Body = ""
		out[i] = t
	}
	return out
}

// Get returns one template with its body.
func Get(id string) (Template, bool) {
	for _, t := range all {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}
