package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// An app that signed in reaches the workspaces its user turned on for it,
// and can only suggest there.
func TestAppWorkspaces(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	ctx := context.Background()
	owner, editor := e.user("o@x.test"), e.user("e@x.test")
	workspace := func(name, owner, plan string) string {
		t.Helper()
		var id string
		if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ($1, $2, $3) RETURNING id::text`, name, owner, plan).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	articles, team, ended, foreign := workspace("Articles", owner, "pro_team"), workspace("Team", editor, "pro_team"),
		workspace("Ended", owner, "free"), workspace("Foreign", editor, "pro_team")
	for _, m := range [][3]string{{articles, owner, "owner"}, {team, editor, "owner"}, {team, owner, "viewer"}, {ended, owner, "owner"}, {foreign, editor, "owner"}} {
		exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, m[0], m[1], m[2])
	}
	e.note(owner, "mine-0001", "Diary", "# Diary\nprivate words", nil, false, false)
	e.note(owner, "art-00001", "Draft", "# Draft\nfirst words\n<!-- role:backend-only -->\nhidden\n<!-- /role:backend-only -->\nend", &articles, false, false)
	e.note(owner, "team-0001", "Team draft", "# Team draft\nnot verified", &team, false, false)
	e.note(owner, "team-0002", "Team doc", "---\nstatus: verified\nai_safe: true\n---\n# Team doc\nchecked", &team, false, false)
	e.note(owner, "forgn-001", "Foreign", "# Foreign\nnot yours", &foreign, false, false)

	// The consent page offers the user's workspaces, off, and propose only
	// where the role allows it.
	client := e.publicClient()
	verifier, challenge := pkce()
	q := authQuery(client, challenge)
	_, body := e.get("/oauth/authorize?"+q.Encode(), owner)
	if !strings.Contains(body, `name="workspace_`+articles+`"`) || !strings.Contains(body, `name="workspace_`+team+`"`) ||
		strings.Contains(body, ended) || strings.Contains(body, foreign) || strings.Count(body, `<option value="propose">`) != 1 ||
		strings.Count(body, `<option value="off" selected>`) != 2 {
		t.Fatalf("consent page: %s", body)
	}
	q.Set("workspace_"+articles, "read")
	q.Set("workspace_"+team, "propose")    // a viewer can't: stays off
	q.Set("workspace_"+foreign, "propose") // not a member: stays off
	back := e.consent(owner, q, "write")
	code, tok := e.token(url.Values{"grant_type": {"authorization_code"}, "code": {back.Get("code")}, "client_id": {client},
		"redirect_uri": {testRedirect}, "code_verifier": {verifier}})
	if code != http.StatusOK {
		t.Fatalf("token: %d %+v", code, tok)
	}
	call := func(tool string, args map[string]any) (string, bool) {
		t.Helper()
		r := e.call(tok.Access, tool, args)
		if r.Result == nil {
			t.Fatalf("%s %v: %+v", tool, args, r.Error)
		}
		return r.text(), r.Result.IsError
	}
	ok := func(tool string, args map[string]any, parts ...string) string {
		t.Helper()
		s, bad := call(tool, args)
		if bad {
			t.Fatalf("%s %v: %s", tool, args, s)
		}
		for _, p := range parts {
			if !strings.Contains(s, p) {
				t.Fatalf("%s %v: %q is missing in %s", tool, args, p, s)
			}
		}
		return s
	}
	refused := func(tool string, args map[string]any, part string) {
		t.Helper()
		if s, bad := call(tool, args); !bad || !strings.Contains(s, part) {
			t.Fatalf("%s %v should be refused with %q: %v %s", tool, args, part, bad, s)
		}
	}

	_, list := e.oauthTools(tok.Access)
	for _, name := range []string{"list_workspaces", "create_doc", "update_doc", "propose_new_doc", "propose_update", "flag_mismatch"} {
		if !strings.Contains(list, `"name":"`+name+`"`) {
			t.Fatalf("no %s in %s", name, list)
		}
	}

	// Which workspaces: names only of the ones that are on.
	s := ok("list_workspaces", nil, articles+" | read only | Articles", "2 more workspace(s)")
	if strings.Contains(s, "Team") || strings.Contains(s, team) || strings.Contains(s, "Ended") || strings.Contains(s, foreign) {
		t.Fatalf("list_workspaces tells too much: %s", s)
	}

	// Without a workspace the tools stay with personal notes.
	if s := ok("list_docs", nil, "mine-0001"); strings.Contains(s, "art-00001") {
		t.Fatalf("personal list: %s", s)
	}
	if s := ok("search", map[string]any{"query": "words"}, "mine-0001"); strings.Contains(s, "art-00001") {
		t.Fatalf("personal search: %s", s)
	}
	ok("get_doc", map[string]any{"id": "mine-0001"}, "private words")

	// Read only.
	ok("list_docs", map[string]any{"workspace": articles}, "art-00001", "Workspace "+articles)
	ok("list_docs", map[string]any{"workspace": articles, "offset": 5})
	ok("search", map[string]any{"workspace": articles, "query": "first"}, "art-00001")
	if s := ok("get_doc", map[string]any{"id": "art-00001"}, "first words", "version: 1"); strings.Contains(s, "hidden\n") {
		t.Fatalf("a role block leaked: %s", s)
	}
	refused("propose_new_doc", map[string]any{"workspace": articles, "content": "# New"}, "only read")
	refused("propose_update", map[string]any{"id": "art-00001", "base_version": 1, "content": "# x"}, "only read")
	refused("flag_mismatch", map[string]any{"id": "art-00001", "message": "wrong"}, "only read")
	refused("update_doc", map[string]any{"id": "art-00001", "content": "# x"}, "only read")
	for _, ws := range []string{team, ended, foreign, "nope"} {
		refused("list_docs", map[string]any{"workspace": ws}, "can't use a workspace")
	}
	for _, id := range []string{"team-0002", "forgn-001"} {
		refused("get_doc", map[string]any{"id": id}, "No note")
	}

	// The user changes it in the app; the same token sees it at once.
	_, b := e.api(owner, http.MethodGet, "/api/mcp/tokens", nil)
	var listed struct {
		Tokens []Token `json:"tokens"`
	}
	_ = json.Unmarshal(b, &listed)
	if len(listed.Tokens) != 1 || len(listed.Tokens[0].Workspaces) != 1 || listed.Tokens[0].Workspaces[articles] != "read" {
		t.Fatalf("listed: %s", b)
	}
	path := "/api/mcp/tokens/" + listed.Tokens[0].ID + "/access"
	set := func(user string, want int, scope string, ws map[string]string) {
		t.Helper()
		if code, b := e.api(user, http.MethodPatch, path, map[string]any{"scope": scope, "workspaces": ws}); code != want {
			t.Fatalf("set access %s %v: %d %s, want %d", scope, ws, code, b, want)
		}
	}
	set(editor, 404, "read", nil)
	set(owner, 404, "", map[string]string{foreign: "read"})
	set(owner, 403, "", map[string]string{team: "propose"})
	set(owner, 403, "", map[string]string{ended: "read"})
	set(owner, 400, "", map[string]string{articles: "write"})
	set(owner, 400, "developer", nil)
	set(owner, 200, "", map[string]string{articles: "propose", team: "read"})

	// Propose: nothing changes until a person accepts.
	refused("create_doc", map[string]any{"workspace": articles, "content": "# New"}, "propose_new_doc")
	refused("update_doc", map[string]any{"id": "art-00001", "content": "# x"}, "propose_update")
	refused("propose_new_doc", map[string]any{"content": "# New"}, "create_doc")
	refused("propose_update", map[string]any{"id": "mine-0001", "content": "# x"}, "update_doc")
	refused("propose_new_doc", map[string]any{"workspace": articles, "content": "---\nstatus: verified\n---\n# New"}, "verified")
	refused("propose_update", map[string]any{"id": "art-00001", "content": "# x"}, "base_version")
	refused("propose_update", map[string]any{"id": "art-00001", "base_version": 9, "content": "# x"}, "version 1")
	ok("propose_new_doc", map[string]any{"workspace": articles, "content": "# New article\nhello", "message": "a draft"}, "review queue")
	view := ok("get_doc", map[string]any{"id": "art-00001"}, "shazydoc:hidden-block")
	view = view[strings.Index(view, "# Draft"):strings.Index(view, "\n<<<END")]
	ok("propose_update", map[string]any{"id": "art-00001", "base_version": 1, "content": strings.Replace(view, "first", "second", 1)}, "review queue")
	ok("flag_mismatch", map[string]any{"id": "art-00001", "message": "old"}, "Reported")
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM workspace_notes WHERE workspace_id = $1`, articles).Scan(&n)
	if n != 1 {
		t.Fatalf("a proposal made a note: %d", n)
	}
	_, b = e.aiAPI(owner, http.MethodGet, "/api/review/"+articles, nil)
	var queue struct {
		Proposals []struct {
			ID, Kind string
			Title    string `json:"note_title"`
			NoteID   string `json:"note_id"`
		}
	}
	_ = json.Unmarshal(b, &queue)
	if len(queue.Proposals) != 3 || queue.Proposals[0].Kind != "create" || queue.Proposals[0].Title != "New article" {
		t.Fatalf("queue: %s", b)
	}
	for _, p := range queue.Proposals[:2] {
		if code, b := e.aiAPI(owner, http.MethodPost, "/api/review/"+articles+"/"+p.ID+"/accept", map[string]any{}); code != http.StatusOK {
			t.Fatalf("accept %s: %d %s", p.Kind, code, b)
		}
	}
	ok("get_doc", map[string]any{"id": queue.Proposals[0].NoteID}, "hello")
	var text string
	_ = e.pool.QueryRow(ctx, `SELECT content_md FROM workspace_notes WHERE workspace_id = $1 AND id = 'art-00001'`, articles).Scan(&text)
	if !strings.Contains(text, "second words") || !strings.Contains(text, "\nhidden\n") {
		t.Fatalf("accepted edit: %q", text)
	}

	// A viewer's app sees what a Read & feedback token sees.
	if s := ok("list_docs", map[string]any{"workspace": team}, "team-0002"); strings.Contains(s, "team-0001") {
		t.Fatalf("a viewer's app sees a draft: %s", s)
	}
	refused("get_doc", map[string]any{"id": "team-0001"}, "No document")

	// An id in two workspaces needs the workspace; a personal note wins.
	e.note(owner, "art-00001", "Copy", "---\nstatus: verified\nai_safe: true\n---\n# Copy", &team, false, false)
	refused("get_doc", map[string]any{"id": "art-00001"}, "more than one")
	ok("get_doc", map[string]any{"id": "art-00001", "workspace": articles}, "second words")
	e.note(owner, "mine-0001", "Copy", "# Copy of the diary", &articles, false, false)
	ok("get_doc", map[string]any{"id": "mine-0001"}, "private words")

	// Personal access changes too; a pasted token has no workspaces.
	set(owner, 200, "read", nil)
	if _, list := e.oauthTools(tok.Access); strings.Contains(list, `"name":"update_doc"`) || !strings.Contains(list, "propose_new_doc") {
		t.Fatalf("read only tools: %s", list)
	}
	refused("propose_new_doc", map[string]any{"content": "# New"}, "only read personal")
	pt, pasted := e.createToken(owner, 30)
	if r := e.call(pasted, "list_docs", map[string]any{"workspace": articles}); r.Error == nil {
		t.Fatalf("a pasted token reads a workspace: %s", r.text())
	}
	if code, _ := e.api(owner, http.MethodPatch, "/api/mcp/tokens/"+pt.ID+"/access", map[string]any{"scope": "write"}); code != http.StatusNotFound {
		t.Fatalf("access of a pasted token: %d", code)
	}

	// The plan ends, the member leaves, the owner turns it off.
	exec(`UPDATE workspaces SET plan = 'free' WHERE id = $1`, articles)
	ok("list_workspaces", nil, "paused")
	refused("list_docs", map[string]any{"workspace": articles}, "plan has ended")
	refused("get_doc", map[string]any{"id": "art-00001", "workspace": articles}, "plan has ended")
	exec(`UPDATE workspaces SET plan = 'pro_team' WHERE id = $1`, articles)
	exec(`DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, team, owner)
	refused("list_docs", map[string]any{"workspace": team}, "can't use a workspace")
	set(owner, 200, "", map[string]string{articles: "off", team: "off"})
	refused("list_docs", map[string]any{"workspace": articles}, "can't use a workspace")
	ok("list_workspaces", nil, "0 workspace(s)")
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'mcp_token.access' AND workspace_id = $1`, articles).Scan(&n)
	if n != 3 {
		t.Fatalf("access changes in the audit log: %d", n)
	}
}
