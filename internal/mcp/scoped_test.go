package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/events"
)

// aiAPI calls the aidocs handler (review queue, feed approvals).
func (e *env) aiAPI(user, method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ai.URL+path, rd)
	if user != "" {
		req.Header.Set("X-Test-User", user)
		req.Header.Set("X-CSRF-Token", "ok")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (e *env) feed(tok string) (*http.Response, string) {
	e.t.Helper()
	resp, err := http.Get(e.ai.URL + "/feed/" + tok)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) scopedToken(user, ws, scope string) (int, map[string]any) {
	e.t.Helper()
	code, b := e.api(user, http.MethodPost, "/api/mcp/tokens", map[string]any{"name": "agent", "days": 30, "scope": scope, "workspace_id": ws})
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return code, out
}

const checkout = "---\nstatus: verified\nai_safe: true\nroles: [backend, frontend, marketing]\nlast_verified: 2026-12-01\n---\n" +
	"# Contract API Checkout\nPOST /checkout takes a cart id.\n" +
	"<!-- role:backend-only -->\nDB password rotation runs nightly.\n<!-- /role:backend-only -->\n" +
	"<!-- role:frontend-only -->\nShow the spinner for 2s.\n<!-- /role:frontend-only -->\n" +
	"Marketing: one-click checkout.\n"

// Phase 2 (docs/planning/phase-2.md P2.3-P2.5): scoped tokens, the two workspace MCP
// endpoints, the review queue and the Read-Only Feed.
func TestWorkspaceAI(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, editor, viewer, outsider := e.user("o@x.test"), e.user("e@x.test"), e.user("v@x.test"), e.user("out@x.test")
	var ws, freeWS string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Shop', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Old', $1, 'free') RETURNING id::text`, owner).Scan(&freeWS); err != nil {
		t.Fatal(err)
	}
	members := []struct{ ws, user, role, lens string }{
		{ws, owner, "owner", ""}, {ws, editor, "editor", "backend"}, {ws, viewer, "viewer", "marketing"}, {freeWS, viewer, "viewer", "marketing"},
	}
	for _, m := range members {
		if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, lens) VALUES ($1, $2, $3, $4)`, m.ws, m.user, m.role, m.lens); err != nil {
			t.Fatal(err)
		}
	}
	e.note(owner, "doc-checkout", "Contract API Checkout", checkout, &ws, false, false)
	e.note(owner, "doc-draft01", "Plan", "---\nstatus: draft\nroles: [backend, marketing]\n---\n# Plan\nsecret roadmap", &ws, false, false)
	e.note(owner, "doc-unsafe1", "Ops", "---\nstatus: verified\nroles: [marketing]\n---\n# Ops\nnot for AI", &ws, false, false)

	// Tokens: bound to the membership's lens; developer needs owner/editor.
	if code, _ := e.scopedToken(viewer, ws, "developer"); code != http.StatusForbidden {
		t.Fatalf("viewer developer token: %d", code)
	}
	if code, _ := e.scopedToken(outsider, ws, "feedback"); code != http.StatusNotFound {
		t.Fatalf("outsider token: %d", code)
	}
	if code, _ := e.scopedToken(viewer, freeWS, "feedback"); code != http.StatusForbidden {
		t.Fatalf("free workspace token: %d", code)
	}
	code, out := e.scopedToken(viewer, ws, "feedback")
	if code != http.StatusCreated {
		t.Fatalf("feedback token: %d %v", code, out)
	}
	fb := out["secret"].(string)
	if tok := out["token"].(map[string]any); tok["lens"] != "marketing" || tok["scope"] != "feedback" {
		t.Fatalf("token binding: %v", tok)
	}
	if !strings.HasSuffix(out["feed_url"].(string), "/feed/"+fb) {
		t.Fatalf("feed url: %v", out["feed_url"])
	}
	code, out = e.scopedToken(editor, ws, "developer")
	if code != http.StatusCreated {
		t.Fatalf("developer token: %d %v", code, out)
	}
	dev := out["secret"].(string)

	// Scopes don't cross endpoints.
	if resp, _ := e.rpcAt("/mcp/developer", fb, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("feedback token on developer endpoint: %d", resp.StatusCode)
	}
	if resp, _ := e.rpc(dev, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("developer token on personal endpoint: %d", resp.StatusCode)
	}
	_, b := e.rpcAt("/mcp/feedback", fb, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, want := range []string{"list_docs", "get_doc", "search_context", "flag_mismatch"} {
		if !strings.Contains(string(b), `"`+want+`"`) {
			t.Fatalf("feedback tools miss %s: %s", want, b)
		}
	}
	if strings.Contains(string(b), "propose_update") {
		t.Fatalf("feedback endpoint offers propose_update: %s", b)
	}

	// Read & Feedback: verified + ai_safe + marketing lens only, whatever
	// the arguments say.
	if g := e.callAt("/mcp/feedback", fb, "get_template", map[string]any{"id": "adr", "role": "backend"}).text(); !strings.Contains(g, "template: adr") {
		t.Fatalf("feedback get_template: %s", g)
	}
	list := e.callAt("/mcp/feedback", fb, "list_docs", map[string]any{"role": "backend"}).text()
	if !strings.Contains(list, "doc-checkout") || strings.Contains(list, "doc-draft01") || strings.Contains(list, "doc-unsafe1") {
		t.Fatalf("feedback list: %s", list)
	}
	doc := e.callAt("/mcp/feedback", fb, "get_doc", map[string]any{"id": "doc-checkout", "role": "backend", "lens": "backend"}).text()
	if strings.Contains(doc, "DB password") || strings.Contains(doc, "spinner") || !strings.Contains(doc, "one-click") {
		t.Fatalf("feedback doc leaked or lost text: %s", doc)
	}
	if r := e.callAt("/mcp/feedback", fb, "get_doc", map[string]any{"id": "doc-draft01"}); r.Result == nil || !r.Result.IsError {
		t.Fatalf("draft readable through feedback: %+v", r)
	}
	if s := e.callAt("/mcp/feedback", fb, "search_context", map[string]any{"query": "password"}).text(); s != "Nothing matched." {
		t.Fatalf("search found a hidden block: %s", s)
	}
	if r := e.callAt("/mcp/feedback", fb, "flag_mismatch", map[string]any{"id": "doc-checkout", "message": "The cart id is now a token."}); r.Result == nil || r.Result.IsError {
		t.Fatalf("flag: %+v", r)
	}

	// Developer: lens view with placeholders, proposals only.
	view := e.callAt("/mcp/developer", dev, "get_doc", map[string]any{"id": "doc-checkout"}).text()
	if !strings.Contains(view, "DB password") || strings.Contains(view, "spinner") || !strings.Contains(view, "shazydoc:hidden-block") {
		t.Fatalf("developer view: %s", view)
	}
	start := strings.Index(view, "---\nstatus")
	end := strings.LastIndex(view, "<<<END")
	body := view[start:end]
	edited := strings.Replace(body, "nightly", "hourly", 1)
	propose := func(args map[string]any) callResult {
		t.Helper()
		return e.callAt("/mcp/developer", dev, "propose_update", args)
	}
	if r := propose(map[string]any{"id": "doc-checkout", "base_version": 9, "content_md": edited}); !r.Result.IsError || !strings.Contains(r.text(), "version 1") {
		t.Fatalf("stale base: %+v", r)
	}
	selfVerify := strings.Replace(edited, "last_verified: 2026-12-01", "last_verified: 2026-12-20", 1)
	if r := propose(map[string]any{"id": "doc-checkout", "base_version": 1, "content_md": selfVerify}); !r.Result.IsError || !strings.Contains(r.text(), "can't mark") {
		t.Fatalf("self-verify allowed: %+v", r)
	}
	dropped := strings.Replace(edited, "<!-- shazydoc:hidden-block 1 -->\n", "", 1)
	if r := propose(map[string]any{"id": "doc-checkout", "base_version": 1, "content_md": dropped}); !r.Result.IsError {
		t.Fatalf("dropping a hidden block was accepted: %+v", r)
	}
	// Owners and editors get a live nudge when the queue changes; viewers don't.
	ownerCh, done1, _ := e.hub.Subscribe(owner)
	defer done1()
	editorCh, done2, _ := e.hub.Subscribe(editor)
	defer done2()
	viewerCh, done3, _ := e.hub.Subscribe(viewer)
	defer done3()
	if r := propose(map[string]any{"id": "doc-checkout", "base_version": 1, "content_md": edited, "message": "Rotation is hourly now.", "role": "owner"}); r.Result.IsError {
		t.Fatalf("propose: %s", r.text())
	}
	for name, ch := range map[string]<-chan events.Event{"owner": ownerCh, "editor": editorCh} {
		select {
		case ev := <-ch:
			if ev.Type != "review" || ev.Workspace != ws {
				t.Fatalf("%s event: %+v", name, ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s got no review event", name)
		}
	}
	select {
	case ev := <-viewerCh:
		t.Fatalf("viewer got %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}

	// Review queue: owners and editors only; accepting writes through the
	// strict base check and keeps other roles' blocks.
	if code, _ := e.aiAPI(viewer, http.MethodGet, "/api/review/"+ws, nil); code != http.StatusForbidden {
		t.Fatalf("viewer queue: %d", code)
	}
	code, b = e.aiAPI(editor, http.MethodGet, "/api/review/"+ws, nil)
	var q struct {
		Proposals []struct {
			ID, Kind, Status string
		} `json:"proposals"`
	}
	_ = json.Unmarshal(b, &q)
	if code != http.StatusOK || len(q.Proposals) != 2 {
		t.Fatalf("queue: %d %s", code, b)
	}
	var updateID, flagID string
	for _, p := range q.Proposals {
		if p.Kind == "update" {
			updateID = p.ID
		} else {
			flagID = p.ID
		}
	}
	if code, b := e.aiAPI(editor, http.MethodPost, "/api/review/"+ws+"/"+flagID+"/accept", nil); code != http.StatusForbidden {
		t.Fatalf("accepting a report: %d %s", code, b)
	}
	if code, b := e.aiAPI(editor, http.MethodPost, "/api/review/"+ws+"/"+updateID+"/accept", nil); code != http.StatusOK {
		t.Fatalf("accept: %d %s", code, b)
	}
	var content string
	var version int
	_ = e.pool.QueryRow(ctx, `SELECT content_md, version FROM workspace_notes WHERE workspace_id = $1 AND id = 'doc-checkout'`, ws).Scan(&content, &version)
	if version != 2 || !strings.Contains(content, "hourly") || !strings.Contains(content, "spinner") || strings.Contains(content, "hidden-block") {
		t.Fatalf("accepted note: v%d %q", version, content)
	}
	// An editor accepted it, so the note waits for the owner to verify it again
	// and drops out of the feed meanwhile.
	if !strings.Contains(content, "status: needs_review\n") {
		t.Fatalf("editor-accepted note still verified: %q", content)
	}
	if _, text := e.feed(fb); strings.Contains(text, "one-click") {
		t.Fatalf("unverified note in feed: %s", text)
	}
	content = strings.Replace(content, "status: needs_review", "status: verified", 1)
	if _, err := e.pool.Exec(ctx, `UPDATE workspace_notes SET content_md = $2 WHERE workspace_id = $1 AND id = 'doc-checkout'`, ws, content); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.aiAPI(editor, http.MethodPost, "/api/review/"+ws+"/"+updateID+"/reject", nil); code != http.StatusConflict {
		t.Fatalf("deciding twice: %d", code)
	}
	if code, b := e.aiAPI(owner, http.MethodPost, "/api/review/"+ws+"/"+flagID+"/resolve", nil); code != http.StatusOK {
		t.Fatalf("resolve: %d %s", code, b)
	}

	// Read-Only Feed: no-store, noindex, marketing slice only.
	resp, text := e.feed(fb)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("feed: %d %v", resp.StatusCode, resp.Header)
	}
	if strings.Contains(text, "hourly") || strings.Contains(text, "spinner") || !strings.Contains(text, "one-click") || strings.Contains(text, "secret roadmap") {
		t.Fatalf("feed content: %s", text)
	}
	if resp, _ := e.feed(dev); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("developer token reads the feed: %d", resp.StatusCode)
	}

	// A likely secret in the marketing slice holds the feed until the
	// token's owner approves it.
	leak := strings.Replace(content, "Marketing: one-click checkout.", "Marketing: one-click checkout. Key "+"AKIA"+"IOSFODNN7"+"EXAMPLE", 1)
	if _, err := e.pool.Exec(ctx, `UPDATE workspace_notes SET content_md = $2, version = 3 WHERE workspace_id = $1 AND id = 'doc-checkout'`, ws, leak); err != nil {
		t.Fatal(err)
	}
	if resp, text := e.feed(fb); resp.StatusCode != http.StatusLocked || strings.Contains(text, "AKIA") {
		t.Fatalf("feed not held: %d %s", resp.StatusCode, text)
	}
	var tokID string
	_ = e.pool.QueryRow(ctx, `SELECT id::text FROM mcp_tokens WHERE scope = 'feedback'`).Scan(&tokID)
	if code, _ := e.aiAPI(owner, http.MethodGet, "/api/ai/tokens/"+tokID+"/findings", nil); code != http.StatusNotFound {
		t.Fatalf("someone else's findings: %d", code)
	}
	code, b = e.aiAPI(viewer, http.MethodGet, "/api/ai/tokens/"+tokID+"/findings", nil)
	var f struct {
		Findings []struct{ Rule, Fingerprint, Excerpt string } `json:"findings"`
	}
	_ = json.Unmarshal(b, &f)
	if code != http.StatusOK || len(f.Findings) != 1 || f.Findings[0].Rule != "aws_access_key" || strings.Contains(string(b), "IOSFODNN7EXAMPLE") {
		t.Fatalf("findings: %d %s", code, b)
	}
	if code, b := e.aiAPI(viewer, http.MethodPost, "/api/ai/tokens/"+tokID+"/approve", map[string]any{"fingerprints": []string{f.Findings[0].Fingerprint}}); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, b)
	}
	if resp, _ := e.feed(fb); resp.StatusCode != http.StatusOK {
		t.Fatalf("feed after approval: %d", resp.StatusCode)
	}

	// A lens change stops the token at once (and the workspace store revokes it).
	if _, err := e.pool.Exec(ctx, `UPDATE workspace_members SET lens = 'frontend' WHERE workspace_id = $1 AND user_id = $2`, ws, viewer); err != nil {
		t.Fatal(err)
	}
	if resp, _ := e.feed(fb); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token survived a lens change: %d", resp.StatusCode)
	}
}
