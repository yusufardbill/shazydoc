package notesync

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// An editor who empties or mostly deletes a workspace note can't lose the
// old text for good: it goes to history with reason large_edit and the
// audit log records it. Small edits and the owner's own edits don't.
func TestEditorLargeEditKeepsHistory(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, editor := e.user("o@example.com"), e.user("e@example.com")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('T', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for u, role := range map[string]string{owner: "owner", editor: "editor"} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, ws, u, role); err != nil {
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
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	history := func(reason string) int {
		return count(`SELECT count(*) FROM workspace_note_history WHERE workspace_id = $1 AND reason = $2`, ws, reason)
	}
	audits := func() int {
		return count(`SELECT count(*) FROM audit_log WHERE workspace_id = $1 AND action = 'note.large_edit'`, ws)
	}

	long := "# Runbook\n" + strings.Repeat("step one, then step two.\n", 20)
	if r := push(owner, change("note-run1", long, e.now, 1, 0)); r.Status != Applied {
		t.Fatalf("owner create: %+v", r)
	}
	// A small edit by the editor keeps nothing extra.
	small := long + "one more line\n"
	if r := push(editor, change("note-run1", small, e.now.Add(1e9), 2, 1)); r.Status != Applied {
		t.Fatalf("editor small edit: %+v", r)
	}
	if history("large_edit") != 0 || audits() != 0 {
		t.Fatal("small edit kept a large_edit copy")
	}
	// Emptying it keeps the old text.
	if r := push(editor, change("note-run1", "", e.now.Add(2e9), 3, 2)); r.Status != Applied || r.Note.ContentMD != "" {
		t.Fatalf("editor wipe: %+v", r)
	}
	code, b := e.do(owner, http.MethodGet, "/api/sync/history?note=note-run1&workspace="+ws, nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"reason":"large_edit"`) || !strings.Contains(string(b), "one more line") {
		t.Fatalf("wiped text in history: %d %s", code, b)
	}
	if audits() != 1 {
		t.Fatalf("audit entries: %d", audits())
	}
	// The owner's own large edit is theirs to make.
	if r := push(owner, change("note-run1", long, e.now.Add(3e9), 4, 3)); r.Status != Applied {
		t.Fatalf("owner restore: %+v", r)
	}
	if r := push(owner, change("note-run1", "# Runbook\n", e.now.Add(4e9), 5, 4)); r.Status != Applied {
		t.Fatalf("owner cut: %+v", r)
	}
	if history("large_edit") != 1 || audits() != 1 {
		t.Fatalf("owner edit counted: history %d, audit %d", history("large_edit"), audits())
	}
}
