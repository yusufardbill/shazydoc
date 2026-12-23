package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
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

	if got := e.toolNames(readTok); got != "list_docs,get_doc,search,list_templates,get_template" {
		t.Fatalf("read token tools: %s", got)
	}
	if got := e.toolNames(tok); got != "list_docs,get_doc,search,create_doc,update_doc,list_templates,get_template" {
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
	// Arguments sent as a JSON string, as some clients do, work too.
	if r := e.call(tok, "create_doc", `{"content":"# Sent as a string"}`); r.Result == nil || r.Result.IsError {
		t.Fatalf("string arguments: %+v", r)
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
	nosync := e.user("nosync@example.com")
	if code, b := e.api(nosync, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "x", "days": 30, "scope": "write"}); code == http.StatusCreated {
		t.Fatalf("an account without sync got a write token: %s", b)
	}
	if code, _ := e.api(me, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "x", "days": 30, "scope": "write", "workspace_id": wsID}); code != http.StatusBadRequest {
		t.Fatalf("write token tied to a workspace: %d", code)
	}
}

// TestFreePlan: the Free plan gets one personal token (read-write is fine),
// its notes count toward the 50-note quota, and 100 tool calls a day.
func TestFreePlan(t *testing.T) {
	e := setup(t)
	e.h.callRL = ratelimit.New(1000, time.Minute) // test the daily cap, not the per-minute one
	free := e.user("free@example.com")
	tok := e.createWriteToken(free)
	code, b := e.api(free, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "y", "days": 30})
	if code != http.StatusConflict || !strings.Contains(string(b), "1 personal AI token") {
		t.Fatalf("second free token: %d %s", code, b)
	}
	code, b = e.api(free, http.MethodGet, "/api/mcp/tokens", nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"calls_per_day":100`) || !strings.Contains(string(b), `"personal_tokens":1`) {
		t.Fatalf("list: %d %s", code, b)
	}

	for i := 0; i < billing.FreeQuota.Notes-1; i++ {
		e.note(free, fmt.Sprintf("note-%05d", i), "n", "x", nil, false, false)
	}
	calls := 0
	r := e.call(tok, "create_doc", map[string]string{"content": "# Fiftieth"})
	calls++
	if r.Result == nil || r.Result.IsError {
		t.Fatalf("50th note: %+v", r)
	}
	r = e.call(tok, "create_doc", map[string]string{"content": "# One too many"})
	calls++
	if r.Result == nil || !r.Result.IsError || !strings.Contains(r.text(), "up to 50 notes") {
		t.Fatalf("51st note: %+v", r)
	}
	// Editing what's there still works.
	r = e.call(tok, "update_doc", map[string]string{"id": "note-00000", "content": "edited"})
	calls++
	if r.Result == nil || r.Result.IsError {
		t.Fatalf("edit over quota: %+v", r)
	}

	for ; calls < billing.FreeQuota.MCPCallsPerDay; calls++ {
		if r := e.call(tok, "list_docs", map[string]any{}); r.Result == nil || r.Result.IsError {
			t.Fatalf("call %d: %+v", calls+1, r)
		}
	}
	if names := e.toolNames(tok); !strings.Contains(names, "list_docs") {
		t.Fatalf("tools/list doesn't count toward the cap: %s", names)
	}
	r = e.call(tok, "list_docs", map[string]any{})
	if r.Result == nil || !r.Result.IsError || !strings.Contains(r.text(), "100 AI tool calls a day") ||
		!strings.Contains(r.text(), "00:00 UTC") || !strings.Contains(r.text(), "Don't retry") {
		t.Fatalf("call over the daily cap: %+v", r)
	}
	// The count lives in the database, so a restart or deploy doesn't reset it.
	var stored int
	if err := e.pool.QueryRow(context.Background(), `SELECT calls FROM mcp_daily_calls WHERE user_id = $1`, free).Scan(&stored); err != nil || stored != 100 {
		t.Fatalf("stored count: %d %v", stored, err)
	}
	_, next := utcDay(e.now)
	code, b = e.api(free, http.MethodGet, "/api/mcp/tokens", nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"calls_today":100`) ||
		!strings.Contains(string(b), `"calls_reset_at":"`+next.Format(time.RFC3339)+`"`) {
		t.Fatalf("list after the cap: %d %s", code, b)
	}
	// The next UTC day starts a new count and drops the old row.
	e.now = next.Add(time.Minute)
	if r := e.call(tok, "list_docs", map[string]any{}); r.Result == nil || r.Result.IsError {
		t.Fatalf("first call of the next day: %+v", r)
	}
	var rows int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM mcp_daily_calls WHERE user_id = $1`, free).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows after a new day: %d %v", rows, err)
	}
	if code, b = e.api(free, http.MethodGet, "/api/mcp/tokens", nil); !strings.Contains(string(b), `"calls_today":1`) {
		t.Fatalf("list on the next day: %d %s", code, b)
	}
	e.now = time.Now().UTC()
	// Paid accounts have no daily cap.
	me := e.user("me@example.com")
	paid := e.createWriteToken(me)
	if r := e.call(paid, "list_docs", map[string]any{}); r.Result == nil || r.Result.IsError {
		t.Fatalf("paid call: %+v", r)
	}
}
