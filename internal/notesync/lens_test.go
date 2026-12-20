package notesync

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Phase 2: viewers get a server-filtered copy (verified notes, their lens's
// blocks only) and only the owner can verify.
func TestViewerLensAndVerifyLock(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, editor, viewer := e.user("o@example.com"), e.user("e@example.com"), e.user("v@example.com")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('T', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for u, role := range map[string]string{owner: "owner", editor: "editor", viewer: "viewer"} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, lens) VALUES ($1, $2, $3, 'marketing')`, ws, u, role); err != nil {
			t.Fatal(err)
		}
	}
	push := func(user string, c Change) Result {
		t.Helper()
		code, b := e.do(user, http.MethodPost, "/api/sync/push?workspace="+ws, pushRequest{Notes: []Change{c}})
		if code != http.StatusOK {
			t.Fatalf("push: %d %s", code, b)
		}
		var r pushResponse
		mustJSON(t, b, &r)
		return r.Results[0]
	}
	doc := "---\nstatus: verified\nroles: [backend, marketing]\n---\n# Checkout\npublic\n<!-- role:backend-only -->\nDB password rotation\n<!-- /role:backend-only -->\nend"
	draft := "# Draft plan\nnot ready"

	if r := push(editor, change("note-ver1", doc, e.now, 1, 0)); r.Status != Rejected || !strings.Contains(r.Error, "owner") {
		t.Fatalf("editor verifying: %+v", r)
	}
	if r := push(owner, change("note-ver1", doc, e.now, 1, 0)); r.Status != Applied {
		t.Fatalf("owner verifying: %+v", r)
	}
	if r := push(editor, change("note-drf1", draft, e.now, 1, 0)); r.Status != Applied {
		t.Fatalf("editor draft: %+v", r)
	}
	// Editors may edit a verified note, but not its last_verified date or ai_safe.
	edited := strings.Replace(doc, "public", "public, edited", 1)
	if r := push(editor, change("note-ver1", edited, e.now.Add(1e9), 2, 1)); r.Status != Applied {
		t.Fatalf("editor edit: %+v", r)
	}
	if r := push(editor, change("note-ver1", strings.Replace(edited, "status: verified", "status: verified\nai_safe: true", 1), e.now.Add(2e9), 3, 2)); r.Status != Rejected {
		t.Fatalf("editor ai_safe: %+v", r)
	}

	code, b := e.do(viewer, http.MethodGet, "/api/sync/pull?cursor=0&workspace="+ws, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer pull: %d %s", code, b)
	}
	if strings.Contains(string(b), "DB password") || strings.Contains(string(b), "not ready") {
		t.Fatalf("viewer pull leaked: %s", b)
	}
	var p pullResponse
	mustJSON(t, b, &p)
	for _, n := range p.Notes {
		switch n.ID {
		case "note-ver1":
			if n.DeletedAt != nil || !strings.Contains(n.ContentMD, "public, edited") || n.Title != "Checkout" {
				t.Fatalf("viewer copy: %+v", n)
			}
		case "note-drf1":
			if n.DeletedAt == nil || n.ContentMD != "" || n.Title != "" {
				t.Fatalf("draft should reach viewers as a tombstone: %+v", n)
			}
		}
	}
	// Editors sync the full note; viewers get no history.
	code, b = e.do(editor, http.MethodGet, "/api/sync/pull?cursor=0&workspace="+ws, nil)
	if code != http.StatusOK || !strings.Contains(string(b), "DB password") {
		t.Fatalf("editor pull: %d", code)
	}
	if code, b := e.do(viewer, http.MethodGet, "/api/sync/history?note=note-ver1&workspace="+ws, nil); code != http.StatusOK || strings.Contains(string(b), "content_md") {
		t.Fatalf("viewer history: %d %s", code, b)
	}
}

func mustJSON(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}
