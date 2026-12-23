package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func (e *env) createProposeToken(user string) string {
	e.t.Helper()
	code, b := e.api(user, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "VPS agent", "days": 30, "scope": "propose"})
	if code != http.StatusCreated {
		e.t.Fatalf("create propose token: %d %s", code, b)
	}
	var out struct {
		Token  Token  `json:"token"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(b, &out)
	if out.Token.Scope != "propose" {
		e.t.Fatalf("scope: %q", out.Token.Scope)
	}
	return out.Secret
}

func (e *env) queue(user, status string) []proposal {
	e.t.Helper()
	code, b := e.api(user, http.MethodGet, "/api/mcp/review?status="+status, nil)
	if code != http.StatusOK {
		e.t.Fatalf("queue: %d %s", code, b)
	}
	var out struct {
		Proposals []proposal `json:"proposals"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		e.t.Fatal(err)
	}
	return out.Proposals
}

func (e *env) decide(user, id, action string, body any) (int, string) {
	e.t.Helper()
	code, b := e.api(user, http.MethodPost, "/api/mcp/review/"+id+"/"+action, body)
	return code, string(b)
}

func TestProposeOnlyToken(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	me := e.user("free@example.com")
	other := e.user("other@example.com")
	tok := e.createProposeToken(me)

	if got := e.toolNames(tok); got != "list_docs,get_doc,search,propose_new_doc,propose_update,flag_mismatch,list_templates,get_template" {
		t.Fatalf("propose token tools: %s", got)
	}
	for _, n := range []string{"create_doc", "update_doc"} {
		if r := e.call(tok, n, map[string]string{"id": "x", "content": "# x"}); r.Error == nil || r.Error.Code != codeInvalidParams {
			t.Fatalf("%s works with a propose token: %+v", n, r)
		}
	}

	// A new note waits in the queue and doesn't exist yet.
	r := e.call(tok, "propose_new_doc", map[string]string{"content": "# Architecture\n\nGo + Postgres.", "message": "From the repo"})
	if r.Result == nil || r.Result.IsError || !strings.Contains(r.text(), "review queue") {
		t.Fatalf("propose new: %+v", r)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM notes WHERE user_id = $1`, me).Scan(&n)
	if n != 0 {
		t.Fatalf("note created before review: %d", n)
	}

	// An edit keeps the note as it is.
	e.note(me, "mine-0001", "Spec", "# Spec\nold", nil, false, false)
	r = e.call(tok, "propose_update", map[string]string{"id": "mine-0001", "content": "# Spec\nnew", "message": "Matches the code"})
	if r.Result == nil || r.Result.IsError {
		t.Fatalf("propose update: %+v", r)
	}
	r = e.call(tok, "flag_mismatch", map[string]string{"id": "mine-0001", "message": "The API section is out of date."})
	if r.Result == nil || r.Result.IsError {
		t.Fatalf("flag: %+v", r)
	}
	var content string
	_ = e.pool.QueryRow(ctx, `SELECT content_md FROM notes WHERE user_id = $1 AND id = 'mine-0001'`, me).Scan(&content)
	if content != "# Spec\nold" {
		t.Fatalf("note changed before review: %q", content)
	}
	// Not someone else's notes, and no empty reports.
	e.note(other, "theirs-001", "Theirs", "x", nil, false, false)
	if r := e.call(tok, "propose_update", map[string]string{"id": "theirs-001", "content": "y"}); r.Result == nil || !r.Result.IsError {
		t.Fatalf("proposed on another account's note: %+v", r)
	}
	if r := e.call(tok, "flag_mismatch", map[string]string{"id": "mine-0001", "message": " "}); r.Result == nil || !r.Result.IsError {
		t.Fatalf("empty report: %+v", r)
	}

	q := e.queue(me, "open")
	if len(q) != 3 {
		t.Fatalf("queue: %+v", q)
	}
	byKind := map[string]proposal{}
	for _, p := range q {
		byKind[p.Kind] = p
	}
	if p := byKind["create"]; p.NoteTitle != "Architecture" || p.Author != "VPS agent" || p.Message != "From the repo" {
		t.Fatalf("create item: %+v", p)
	}
	if p := byKind["update"]; p.BaseContent != "# Spec\nold" || p.Content != "# Spec\nnew" || p.BaseVersion != 1 || p.NoteVersion != 1 {
		t.Fatalf("update item: %+v", p)
	}
	if len(e.queue(other, "open")) != 0 {
		t.Fatal("another account sees the queue")
	}
	if code, _ := e.decide(other, byKind["update"].ID, "accept", nil); code != http.StatusConflict {
		t.Fatalf("another account decided: %d", code)
	}

	// Wrong actions for a kind.
	if code, _ := e.decide(me, byKind["mismatch"].ID, "accept", nil); code != http.StatusBadRequest {
		t.Fatalf("accepted a report: %d", code)
	}
	if code, _ := e.decide(me, byKind["update"].ID, "resolve", nil); code != http.StatusBadRequest {
		t.Fatalf("resolved an edit: %d", code)
	}

	// Accept: the note is created / edited, with history for the edit.
	if code, b := e.decide(me, byKind["create"].ID, "accept", nil); code != http.StatusOK {
		t.Fatalf("accept create: %d %s", code, b)
	}
	var title string
	if err := e.pool.QueryRow(ctx, `SELECT title FROM notes WHERE user_id = $1 AND id = $2 AND workspace_id IS NULL`, me, byKind["create"].NoteID).Scan(&title); err != nil || title != "Architecture" {
		t.Fatalf("created note: %q %v", title, err)
	}
	if code, b := e.decide(me, byKind["update"].ID, "accept", nil); code != http.StatusOK {
		t.Fatalf("accept update: %d %s", code, b)
	}
	var reason string
	_ = e.pool.QueryRow(ctx, `SELECT content_md FROM notes WHERE user_id = $1 AND id = 'mine-0001'`, me).Scan(&content)
	_ = e.pool.QueryRow(ctx, `SELECT reason FROM note_history WHERE user_id = $1 AND note_id = 'mine-0001'`, me).Scan(&reason)
	if content != "# Spec\nnew" || reason != "ai_edit" {
		t.Fatalf("after accept: %q %q", content, reason)
	}
	if code, _ := e.decide(me, byKind["update"].ID, "accept", nil); code != http.StatusConflict {
		t.Fatalf("decided twice: %d", code)
	}
	if code, b := e.decide(me, byKind["mismatch"].ID, "resolve", nil); code != http.StatusOK {
		t.Fatalf("resolve: %d %s", code, b)
	}
	if len(e.queue(me, "open")) != 0 || len(e.queue(me, "done")) != 3 {
		t.Fatal("queue after decisions")
	}
	var audits int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor_id = $1 AND action LIKE 'ai_proposal.%'`, me).Scan(&audits)
	if audits != 6 {
		t.Fatalf("audit rows: %d", audits)
	}
}

func TestProposeStaleAndFindings(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	me := e.user("me@example.com")
	tok := e.createProposeToken(me)
	e.note(me, "mine-0001", "Spec", "# Spec\nold", nil, false, false)

	if r := e.call(tok, "propose_update", map[string]string{"id": "mine-0001", "content": "# Spec\nold"}); r.Result == nil || !strings.Contains(r.text(), "No changes") {
		t.Fatalf("no-op proposal: %+v", r)
	}
	e.call(tok, "propose_update", map[string]string{"id": "mine-0001", "content": "# Spec\nnew"})
	// The user edits the note meanwhile: the proposal goes stale.
	if _, err := e.pool.Exec(ctx, `UPDATE notes SET content_md = 'mine', version = 2 WHERE user_id = $1 AND id = 'mine-0001'`, me); err != nil {
		t.Fatal(err)
	}
	p := e.queue(me, "open")[0]
	if p.NoteVersion != 2 || p.BaseVersion != 1 {
		t.Fatalf("versions: %+v", p)
	}
	if code, b := e.decide(me, p.ID, "accept", nil); code != http.StatusConflict || !strings.Contains(b, "stale") {
		t.Fatalf("stale accept: %d %s", code, b)
	}
	if done := e.queue(me, "done"); len(done) != 1 || done[0].Status != "stale" {
		t.Fatalf("after stale: %+v", done)
	}

	// A secret in a proposal needs the user's confirmation.
	r := e.call(tok, "propose_new_doc", map[string]string{"content": "# Keys\nAKIAIOSFODNN7EXAMPLE"})
	if !strings.Contains(r.text(), "flagged") {
		t.Fatalf("findings not mentioned: %s", r.text())
	}
	p = e.queue(me, "open")[0]
	if len(p.Findings) == 0 {
		t.Fatal("no findings")
	}
	if code, _ := e.decide(me, p.ID, "accept", nil); code != http.StatusBadRequest {
		t.Fatalf("accepted without confirming findings: %d", code)
	}
	if code, b := e.decide(me, p.ID, "accept", map[string]bool{"acknowledge_findings": true}); code != http.StatusOK {
		t.Fatalf("accept with findings: %d %s", code, b)
	}
}

func TestProposeLimits(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	me := e.user("me@example.com")
	tok := e.createProposeToken(me)
	for i := 0; i < personalPropHour; i++ {
		if r := e.call(tok, "propose_new_doc", map[string]string{"content": "# Note"}); r.Result == nil || r.Result.IsError {
			t.Fatalf("proposal %d: %+v", i, r)
		}
	}
	if r := e.call(tok, "propose_new_doc", map[string]string{"content": "# Note"}); r.Result == nil || !r.Result.IsError || !strings.Contains(r.text(), "this hour") {
		t.Fatalf("hourly limit: %+v", r)
	}
	// The queue holds at most maxPersonalOpen open items.
	if _, err := e.pool.Exec(ctx, `INSERT INTO ai_proposals (user_id, note_id, kind, base_version, author_type)
		SELECT $1, 'filler-' || g, 'create', 0, 'ai-agent' FROM generate_series(1, $2) g`, me, maxPersonalOpen); err != nil {
		t.Fatal(err)
	}
	tok2 := e.createProposeToken(me)
	if r := e.call(tok2, "propose_new_doc", map[string]string{"content": "# Note"}); r.Result == nil || !r.Result.IsError || !strings.Contains(r.text(), "full") {
		t.Fatalf("queue cap: %+v", r)
	}
	// A workspace can't hold a 'create' item, and every item has one queue.
	if _, err := e.pool.Exec(ctx, `INSERT INTO ai_proposals (note_id, kind, base_version, author_type) VALUES ('x', 'update', 0, 'ai-agent')`); err == nil {
		t.Fatal("proposal without a queue")
	}
}

func TestProposeOAuthScope(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	me := e.user("me@example.com")
	c := e.publicClient()

	// The consent page offers Propose only, preselected when the app asks for it.
	_, ch := pkce()
	_, page := e.get("/oauth/authorize?"+authQuery(c, ch, "scope", "notes:read notes:propose").Encode(), me)
	if !strings.Contains(page, `value="propose" checked`) || strings.Contains(page, `value="write" checked`) {
		t.Fatalf("consent page: %s", page)
	}

	out := e.connect(me, c, "propose")
	if out.Scope != "notes:read notes:propose" {
		t.Fatalf("scope: %q", out.Scope)
	}
	if _, got := e.oauthTools(out.Access); !strings.Contains(got, "propose_update") || strings.Contains(got, `"update_doc"`) {
		t.Fatalf("tools: %s", got)
	}
	var scope string
	_ = e.pool.QueryRow(context.Background(), `SELECT scope FROM mcp_tokens WHERE user_id = $1`, me).Scan(&scope)
	if scope != "propose" {
		t.Fatalf("token scope: %q", scope)
	}
	_, meta := e.get("/.well-known/oauth-authorization-server", "")
	if !strings.Contains(meta, "notes:propose") {
		t.Fatalf("metadata: %s", meta)
	}
}
