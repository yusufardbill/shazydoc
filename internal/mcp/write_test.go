package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func (e *env) createWriteToken(user string) string {
	e.t.Helper()
	code, b := e.api(user, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "Claude Code", "days": 30, "scope": "write"})
	if code != http.StatusCreated {
		e.t.Fatalf("create write token: %d %s", code, b)
	}
	var out struct {
		Token  Token  `json:"token"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(b, &out)
	if out.Token.Scope != "write" {
		e.t.Fatalf("scope: %q", out.Token.Scope)
	}
	return out.Secret
}

func (e *env) toolNames(tok string) string {
	e.t.Helper()
	_, b := e.rpc(tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var list struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	_ = json.Unmarshal(b, &list)
	var names []string
	for _, tl := range list.Result.Tools {
		names = append(names, tl.Name)
	}
	return strings.Join(names, ",")
}

func TestWriteToken(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	me := e.user("me@example.com")
	other := e.user("other@example.com")
	_, readTok := e.createToken(me, 30)
	tok := e.createWriteToken(me)

	if got := e.toolNames(readTok); got != "list_docs,get_doc,search" {
		t.Fatalf("read token tools: %s", got)
	}
	if got := e.toolNames(tok); got != "list_docs,get_doc,search,create_doc,update_doc" {
		t.Fatalf("write token tools: %s", got)
	}
	if r := e.call(readTok, "create_doc", map[string]string{"content": "# x"}); r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Fatalf("read token created a note: %+v", r)
	}
	for _, n := range []string{"delete_doc", "trash_doc"} {
		if r := e.call(tok, n, map[string]string{"id": "x"}); r.Error == nil {
			t.Fatalf("%s exists", n)
		}
	}

	// create_doc makes a personal note with a derived title.
	r := e.call(tok, "create_doc", map[string]string{"content": "# Plan for key rotation\n\nSteps here."})
	if r.Result == nil || r.Result.IsError {
		t.Fatalf("create: %+v", r)
	}
	id := regexp.MustCompile(`note ([0-9a-f-]{36})`).FindStringSubmatch(r.text())
	if id == nil {
		t.Fatalf("no id in %q", r.text())
	}
	var title string
	var ws *string
	var version int
	if err := e.pool.QueryRow(ctx, `SELECT title, workspace_id::text, version FROM notes WHERE user_id = $1 AND id = $2`, me, id[1]).
		Scan(&title, &ws, &version); err != nil {
		t.Fatal(err)
	}
	if title != "Plan for key rotation" || ws != nil || version != 1 {
		t.Fatalf("created note: %q %v %d", title, ws, version)
	}
	if r := e.call(tok, "create_doc", map[string]string{"content": "  \n"}); r.Result == nil || !r.Result.IsError {
		t.Fatalf("empty content accepted: %+v", r)
	}

	// update_doc replaces the content and keeps the old one in history.
	e.note(me, "mine-0001", "Groceries", "# Groceries\neggs", nil, false, false)
	if _, err := e.pool.Exec(ctx, `UPDATE notes SET is_pinned = true WHERE user_id = $1 AND id = 'mine-0001'`, me); err != nil {
		t.Fatal(err)
	}
	r = e.call(tok, "update_doc", map[string]string{"id": "mine-0001", "content": "# Groceries\neggs\nmilk"})
	if r.Result == nil || r.Result.IsError || !strings.Contains(r.text(), "history") {
		t.Fatalf("update: %+v", r)
	}
	var content string
	var pinned bool
	if err := e.pool.QueryRow(ctx, `SELECT content_md, is_pinned, version FROM notes WHERE user_id = $1 AND id = 'mine-0001'`, me).
		Scan(&content, &pinned, &version); err != nil {
		t.Fatal(err)
	}
	if content != "# Groceries\neggs\nmilk" || !pinned || version != 2 {
		t.Fatalf("updated note: %q pinned=%v v%d", content, pinned, version)
	}
	var oldContent, reason string
	if err := e.pool.QueryRow(ctx, `SELECT content_md, reason FROM note_history WHERE user_id = $1 AND note_id = 'mine-0001'`, me).
		Scan(&oldContent, &reason); err != nil {
		t.Fatal(err)
	}
	if oldContent != "# Groceries\neggs" || reason != "ai_edit" {
		t.Fatalf("history: %q %q", oldContent, reason)
	}

	// No edits to other people's, trashed, deleted or workspace notes.
	var wsID string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Team', $1, 'pro_team') RETURNING id::text`, me).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	e.note(other, "theirs-001", "Theirs", "secret", nil, false, false)
	e.note(me, "trash-0001", "Old", "old", nil, true, false)
	e.note(me, "gone-00001", "Gone", "", nil, false, true)
	e.note(me, "wsnote-001", "Team", "team", &wsID, false, false)
	for _, nid := range []string{"theirs-001", "trash-0001", "gone-00001", "wsnote-001", "nope-00001"} {
		r := e.call(tok, "update_doc", map[string]string{"id": nid, "content": "overwritten"})
		if r.Result == nil || !r.Result.IsError {
			t.Errorf("%s: edited: %+v", nid, r)
		}
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM notes WHERE content_md = 'overwritten'`).Scan(&n)
	var wn int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM workspace_notes WHERE content_md = 'overwritten'`).Scan(&wn)
	if n != 0 || wn != 0 {
		t.Fatalf("overwrote %d notes and %d workspace notes", n, wn)
	}

	// Notes too long to read whole through get_doc can't be edited.
	e.note(me, "long-00001", "Long", strings.Repeat("a", maxDocBytes+1), nil, false, false)
	if r := e.call(tok, "update_doc", map[string]string{"id": "long-00001", "content": "short"}); r.Result == nil || !r.Result.IsError {
		t.Fatalf("long note edited: %+v", r)
	}

	// Rotating keeps the scope; the plan is still required.
	code, b := e.api(me, http.MethodGet, "/api/mcp/tokens", nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"scope":"write"`) {
		t.Fatalf("list: %d %s", code, b)
	}
	free := e.user("free@example.com")
	if code, b := e.api(free, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "x", "days": 30, "scope": "write"}); code == http.StatusCreated {
		t.Fatalf("free plan got a write token: %s", b)
	}
	if code, _ := e.api(me, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "x", "days": 30, "scope": "write", "workspace_id": wsID}); code != http.StatusBadRequest {
		t.Fatalf("write token tied to a workspace: %d", code)
	}
}
