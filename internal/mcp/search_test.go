package mcp

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSearchWords(t *testing.T) {
	for q, want := range map[string][]string{
		"Deploy  rollback":                {"deploy", "rollback"},
		`how do I "Deploy", then deploy?`: {"how", "do", "i", "deploy", "then"},
		"100% .env a_b ... C++":           {"100%", ".env", "a_b", "...", "c++"},
		"a b c d e f g h i j k l":         {"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"},
		"Catatan RAPAT, Übersicht (2026)": {"catatan", "rapat", "übersicht", "2026"},
	} {
		if got := searchWords(q); !slices.Equal(got, want) {
			t.Errorf("searchWords(%q) = %q, want %q", q, got, want)
		}
	}
	for _, q := range []string{"", "  \n", strings.Repeat("a", maxQueryRunes+1), "a\x00b", "a\xff"} {
		if _, ok := cleanQuery(q); ok {
			t.Errorf("cleanQuery(%q) passed", q)
		}
	}
}

func TestSnippet(t *testing.T) {
	far := strings.Repeat("filler ", 60)
	// The place with both words wins over the first place with one.
	got := snippet("rollback "+far+"the deploy needs a rollback plan "+far, []string{"deploy", "rollback"})
	if !strings.Contains(got, "deploy needs a rollback plan") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Errorf("snippet: %q", got)
	}
	// İ is one byte longer in lowercase; the snippet must still line up.
	got = snippet(strings.Repeat("İ", 400)+" the Deploy step "+strings.Repeat("ß", 400), []string{"deploy"})
	if !strings.Contains(got, "the Deploy step") || !utf8.ValidString(got) {
		t.Errorf("non-ASCII snippet: %q", got)
	}
	// A match in the title only: the start of the text.
	if got = snippet("short text", []string{"deploy"}); got != "short text" {
		t.Errorf("no match: %q", got)
	}
}

// inOrder fails when an id is missing from out or
// the ids come in another order.
func inOrder(t *testing.T, out string, ids ...string) {
	t.Helper()
	last := -1
	for _, id := range ids {
		i := strings.Index(out, id)
		if i <= last {
			t.Fatalf("%s missing or out of order (want %v): %s", id, ids, out)
		}
		last = i
	}
}

func TestSearchRanksPersonalNotes(t *testing.T) {
	e := setup(t)
	me := e.user("me@example.com")
	_, tok := e.createToken(me, 30)
	// Added best first, and each one is older than the next, so sorting by
	// update time would give the reverse order.
	for i, n := range []struct{ id, title, text string }{
		{"rank-title2", "Deploy rollback", "steps"},
		{"rank-title1", "Deploy guide", "with a rollback"},
		{"rank-phrase", "Ops", "the deploy rollback runbook"},
		{"rank-both-1", "Ops", "rollback, or a new deploy"},
		{"rank-part-t", "Rollback", "nothing else"},
		{"rank-part-b", "Notes", "one deploy"},
	} {
		e.note(me, n.id, n.title, n.text, nil, false, false)
		if _, err := e.pool.Exec(context.Background(), `UPDATE notes SET updated_at = $2 WHERE id = $1`, n.id, time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	e.note(me, "rank-nothing", "Groceries", "eggs", nil, false, false)

	out := e.call(tok, "search", map[string]string{"query": "Deploy rollback"}).text()
	inOrder(t, out, "rank-title2", "rank-title1", "rank-phrase", "rank-both-1", "rank-part-t", "rank-part-b")
	if strings.Contains(out, "rank-nothing") || !strings.Contains(out, "6 match(es), best first") || !strings.Contains(out, "every keyword come first (4)") {
		t.Fatalf("search: %s", out)
	}
	// Equal matches: newest first.
	out = e.call(tok, "search", map[string]string{"query": "ops"}).text()
	inOrder(t, out, "rank-both-1", "rank-phrase")
	// Word order and sentences don't matter; nothing with every word says so.
	out = e.call(tok, "search", map[string]string{"query": "rollback kubernetes"}).text()
	if !strings.Contains(out, "No note has every keyword") || !strings.Contains(out, "rank-part-t") {
		t.Fatalf("partial: %s", out)
	}
	if out = e.call(tok, "search", map[string]string{"query": "kubernetes"}).text(); out != noMatch {
		t.Fatalf("no match: %s", out)
	}
}

// Text a role can't see must not match, count or move a result up.
func TestSearchRanksOnlyVisibleText(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, viewer := e.user("o@x.test"), e.user("v@x.test")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Shop', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, lens) VALUES ($1, $2, 'owner', 'backend'), ($1, $3, 'viewer', 'marketing')`, ws, owner, viewer); err != nil {
		t.Fatal(err)
	}
	const head = "---\nstatus: verified\nai_safe: true\nroles: [backend, marketing]\nlast_verified: 2026-12-01\n---\n"
	const hidden = "\n<!-- role:backend-only -->\nthe payment password\n<!-- /role:backend-only -->\n"
	docs := []struct{ id, title, text string }{
		{"ws-hidden-1", "Alpha", head + "# Alpha\ncheckout" + hidden},
		{"ws-plain-01", "Beta", head + "# Beta\ncheckout"},
		{"ws-title-01", "Checkout", head + "# Checkout\ntext"},
		{"ws-secret-1", "Gamma", head + "# Gamma\nnothing here" + hidden},
		{"ws-draft-01", "Checkout payment", "---\nstatus: draft\nroles: [marketing]\n---\n# Checkout payment"},
	}
	for i, d := range docs {
		e.note(owner, d.id, d.title, d.text, &ws, false, false)
		if _, err := e.pool.Exec(ctx, `UPDATE workspace_notes SET updated_at = $2 WHERE id = $1`, d.id, time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	token := func(user, scope string) string {
		code, out := e.scopedToken(user, ws, scope)
		if code != http.StatusCreated {
			t.Fatalf("%s token: %d %v", scope, code, out)
		}
		return out["secret"].(string)
	}
	fb, dev := token(viewer, "feedback"), token(owner, "developer")

	// Marketing: "payment" is only in blocks and documents it can't read.
	out := e.callAt("/mcp/feedback", fb, "search_context", map[string]any{"query": "checkout payment", "lens": "backend"}).text()
	inOrder(t, out, "ws-title-01", "ws-plain-01", "ws-hidden-1")
	for _, leak := range []string{"ws-secret-1", "ws-draft-01", "password"} {
		if strings.Contains(out, leak) {
			t.Fatalf("search leaked %s: %s", leak, out)
		}
	}
	if !strings.Contains(out, "No note has every keyword") {
		t.Fatalf("a hidden match was counted: %s", out)
	}
	if out = e.callAt("/mcp/feedback", fb, "search_context", map[string]any{"query": "payment password"}).text(); out != noMatch {
		t.Fatalf("hidden text matched: %s", out)
	}
	// Backend sees the block, so there it does count.
	out = e.callAt("/mcp/developer", dev, "search", map[string]any{"query": "checkout payment"}).text()
	inOrder(t, out, "ws-hidden-1", "ws-title-01", "ws-secret-1", "ws-plain-01")
	if !strings.Contains(out, "every keyword come first (1)") {
		t.Fatalf("developer search: %s", out)
	}
}
