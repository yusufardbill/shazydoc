package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yusufardbill/shazydoc/shared/templates"
)

// The built-in templates, offered on every MCP endpoint so an agent knows
// how a note made from one is laid out and can write new ones the same way.

var templateTools = []map[string]any{
	{
		"name":        "list_templates",
		"title":       "List templates",
		"description": "List Shazydoc's built-in note templates (ADR, PRD, Gherkin, HLA and more): id, name, what each is for and when it fits the user's situation.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		"annotations": readOnly,
	},
	{
		"name":  "get_template",
		"title": "Read a template",
		"description": "Read one template: how to fill it, and its Markdown skeleton. A note made from it starts with the same " +
			"frontmatter line (template: <id>). Replace the italic prompts and placeholders with real content.",
		"inputSchema": map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"id": map[string]any{"type": "string", "description": "The template id from list_templates."}},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
		"annotations": readOnly,
	},
}

// templatesHint tells agents how to pick and use a template, also for users
// who don't know what an ADR or a PRD is.
const templatesHint = "A note whose frontmatter has template: <id> follows that built-in template; get_template explains its sections. " +
	"When the user names a document type (ADR, PRD, Gherkin feature, architecture overview, RFC, bug report, meeting notes, " +
	"API contract, frontend integration), start from the matching template. " +
	"When the user only describes what they want to build, decide or record, don't ask them for a document type: " +
	"if you're missing something that changes the choice, ask at most 3 short questions, then call list_templates, " +
	"match their story to each template's When line, and say in one line which document you'll write and why before writing it. " +
	"Use more than one template when the story needs it, and write plainly for whoever asked, not only for developers. " +
	"When asked to spec a project before coding, use the Spec before code pack (the spec-* templates): one note per step, " +
	"start with spec-state and keep it current, carry REQ IDs from the BRD into the SRD, plan and verification, " +
	"and don't write application code until the BRD, SRD and plan are approved. If a spec-state note exists, read it first and continue from its current step. "

func withTemplates(tools []map[string]any) []map[string]any {
	return append(append([]map[string]any{}, tools...), templateTools...)
}

// templateTool answers list_templates and get_template; ok is false for any
// other tool. decode reads the arguments the endpoint's way.
func templateTool(name string, raw json.RawMessage, decode func(json.RawMessage, any) error) (res toolResult, ok bool, err error) {
	switch name {
	case "list_templates":
		var b strings.Builder
		for _, t := range templates.List() {
			pack := ""
			if t.Pack == "spec" {
				pack = " (Spec before code pack)"
			}
			fmt.Fprintf(&b, "- %s: %s%s. %s When: %s\n", t.ID, t.Name, pack, t.Description, t.When)
		}
		return textResult(b.String()), true, nil
	case "get_template":
		var a struct {
			ID string `json:"id"`
		}
		if decode(raw, &a) != nil {
			return toolResult{}, true, errBadArgs
		}
		t, found := templates.Get(a.ID)
		if !found {
			return toolError("No template with that id. Use list_templates to see them."), true, nil
		}
		return textResult(fmt.Sprintf("# %s (%s)\n\nHow to fill it: %s\n\nMarkdown skeleton:\n\n%s", t.Name, t.ID, t.Guide, t.Body)), true, nil
	}
	return toolResult{}, false, nil
}
