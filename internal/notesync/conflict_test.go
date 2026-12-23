package notesync

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A pin or a move to Trash made on an old copy never brings the old text back.
func TestMetaOnlyChangeKeepsNewerText(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	t0 := e.now.Add(-time.Hour)
	e.push(alice, change(noteA, "# Old", t0, 1, 0))
	e.push(alice, change(noteA, "# New text", t0.Add(time.Minute), 2, 1))

	pin := change(noteA, "# Old", t0.Add(2*time.Minute), 2, 1)
	pin.IsPinned, pin.MetaOnly = true, true
	r := e.push(alice, pin)[0]
	if r.Status != Applied || r.Kept || r.Note.ContentMD != "# New text" || r.Note.Title != "# New text" || !r.Note.IsPinned || r.Note.Version != 3 {
		t.Fatalf("stale pin: %+v %+v", r, r.Note)
	}
	if h := e.history(alice, noteA); len(h) != 0 {
		t.Fatalf("a pin adds no history: %+v", h)
	}
	// An older pin loses as usual, and leaves no history either.
	pin = change(noteA, "# Old", t0, 2, 1)
	pin.MetaOnly = true
	if r = e.push(alice, pin)[0]; r.Status != ServerWon || r.Kept || !r.Note.IsPinned {
		t.Fatalf("older pin: %+v", r)
	}
	if h := e.history(alice, noteA); len(h) != 0 {
		t.Fatalf("history after a lost pin: %+v", h)
	}
	// Deleted forever still wins over a pin.
	del := change(noteA, "", t0.Add(3*time.Minute), 4, 3)
	del.DeletedAt = &Time{t0.Add(3 * time.Minute)}
	e.push(alice, del)
	pin = change(noteA, "# Old", t0.Add(4*time.Minute), 5, 1)
	pin.MetaOnly = true
	if r = e.push(alice, pin)[0]; r.Status != ServerWon || r.Note.DeletedAt == nil {
		t.Fatalf("pin after delete forever: %+v", r)
	}
	// Unknown here (never seen by this server): stored as sent.
	other := change("22222222-2222-4222-8222-222222222222", "# Other", t0, 4, 3)
	other.MetaOnly = true
	if r = e.push(alice, other)[0]; r.Status != Applied || r.Note.ContentMD != "# Other" {
		t.Fatalf("unknown note: %+v", r)
	}
}

// Kept tells the app that two texts met and one went to history.
func TestKeptMarksRealConflicts(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	t0 := e.now.Add(-time.Hour)
	for _, c := range []struct {
		text   string
		at     time.Duration
		base   int
		status string
		kept   bool
	}{
		{"# One", 0, 0, Applied, false},
		{"# Two", 1, 1, Applied, false},
		{"# Three", 2, 1, Applied, true},  // newer edit on an old base wins
		{"# Late", 1, 1, ServerWon, true}, // older edit loses
		{"# Three", 3, 1, Applied, false}, // same text: nothing to tell
	} {
		r := e.push(alice, change(noteA, c.text, t0.Add(c.at*time.Minute), 1, c.base))[0]
		if r.Status != c.status || r.Kept != c.kept {
			t.Fatalf("%s: %+v", c.text, r)
		}
	}
}

// Two editors change the same verified note: the second still holds
// "status: verified" from before the first edit. That is no attempt to
// verify, so the edit is stored as needs_review instead of being refused.
func TestStaleVerifiedCopyIsNotRefused(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, ed1, ed2 := e.user("o@example.com"), e.user("e1@example.com"), e.user("e2@example.com")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('T', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for u, role := range map[string]string{owner: "owner", ed1: "editor", ed2: "editor"} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, ws, u, role); err != nil {
			t.Fatal(err)
		}
	}
	push := func(user, body string, at int, base int) Result {
		t.Helper()
		code, b := e.do(user, http.MethodPost, "/api/sync/push?workspace="+ws,
			pushRequest{Notes: []Change{change(noteA, "---\nstatus: verified\n---\n"+body, e.now.Add(time.Duration(at)*time.Second-time.Hour), 1, base)}})
		if code != http.StatusOK {
			t.Fatalf("push: %d %s", code, b)
		}
		var r pushResponse
		mustJSON(t, b, &r)
		return r.Results[0]
	}
	push(owner, "# Doc", 0, 0)
	first := push(ed1, "# Doc by one", 1, 1)
	if first.Status != Applied || !strings.Contains(first.Note.ContentMD, "needs_review") {
		t.Fatalf("first edit: %+v", first)
	}
	r := push(ed2, "# Doc by two", 2, 1)
	if r.Status != Applied || !r.Kept || !strings.Contains(r.Note.ContentMD, "status: needs_review") || !strings.Contains(r.Note.ContentMD, "by two") {
		t.Fatalf("second editor: %+v", r)
	}
	// Typing on while the first push was on its way: their own text, no conflict to report.
	r = push(ed2, "# Doc by two, more", 3, 1)
	if r.Status != Applied || r.Kept || !strings.Contains(r.Note.ContentMD, "status: needs_review") {
		t.Fatalf("same editor went on typing: %+v", r)
	}
	// Having seen needs_review, writing verified is still refused.
	if r = push(ed2, "# Doc", 4, r.Note.Version); r.Status != Rejected {
		t.Fatalf("editor verifying: %+v", r)
	}
}
