package account_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yusufardbill/shazydoc/internal/account"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

func TestExportAndDelete(t *testing.T) {
	pool := testdb.Open(t, "account_test")
	ctx := context.Background()
	alice := testdb.User(t, pool, "alice@x.io")
	bob := testdb.User(t, pool, "bob@x.io")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO notes (user_id, id, title, content_md, updated_at, version) VALUES ($1, 'note-aaaa-1', 'Hello', 'body "quoted"', now(), 1)`, alice)
	exec(`INSERT INTO subscriptions (user_id, plan, period, starts_at, ends_at) VALUES ($1, 'pro_team', 'monthly', now(), now() + interval '1 month')`, alice)
	exec(`INSERT INTO share_links (slug, user_id, note_id) VALUES ('AAAAAAAAAAAAAAAAAAAAAA', $1, 'note-aaaa-1')`, alice)
	exec(`INSERT INTO magic_links (token_hash, email, expires_at) VALUES ('\x01', 'alice@x.io', now())`)
	var shared string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Team', $1, 'pro_team') RETURNING id::text`, alice).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'editor')`, shared, alice, bob)
	exec(`INSERT INTO workspace_invites (workspace_id, email, role, expires_at) VALUES ($1, 'alice@x.io', 'viewer', now())`, shared)

	auth := func(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
		id := r.Header.Get("X-Test-User")
		var email string
		if pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email) != nil {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
			return identity.Identity{}, false
		}
		return identity.Identity{UserID: id, Email: email}, true
	}
	cleared := false
	srv := httptest.NewServer(account.New(pool, account.Config{Auth: auth,
		ClearSession: func(http.ResponseWriter) { cleared = true },
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil))}))
	defer srv.Close()
	do := func(user, method, path string, body any) (int, []byte) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		req.Header.Set("X-Test-User", user)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	code, b := do(alice, "GET", "/api/account/export", nil)
	var exp struct {
		Account struct{ Email string }
		Notes   []map[string]any
		Subs    []map[string]any `json:"subscriptions"`
		WS      []map[string]any `json:"workspaces"`
		Shares  []map[string]any `json:"share_links"`
		History []map[string]any `json:"note_history"`
	}
	if code != 200 || json.Unmarshal(b, &exp) != nil || exp.Account.Email != "alice@x.io" || len(exp.Notes) != 1 ||
		exp.Notes[0]["content_md"] != `body "quoted"` || len(exp.Subs) != 1 || len(exp.WS) != 1 || len(exp.Shares) != 1 || exp.History == nil {
		t.Fatalf("export: %d %s", code, b)
	}
	if strings.Contains(string(b), bob) {
		t.Fatal("export leaks another account")
	}

	if code, _ := do(alice, "DELETE", "/api/account", map[string]string{"confirm_email": "wrong@x.io"}); code != 400 {
		t.Fatalf("wrong confirm: %d", code)
	}
	if code, _ := do(alice, "DELETE", "/api/account", map[string]string{"confirm_email": "ALICE@x.io"}); code != 409 {
		t.Fatalf("shared workspace: %d", code)
	}
	exec(`DELETE FROM workspace_members WHERE user_id = $1`, bob)
	if code, b := do(alice, "DELETE", "/api/account", map[string]string{"confirm_email": "alice@x.io"}); code != 200 || !cleared {
		t.Fatalf("delete: %d %s", code, b)
	}
	for table, q := range map[string]string{
		"users":         `SELECT count(*) FROM users WHERE id = $1`,
		"notes":         `SELECT count(*) FROM notes WHERE user_id = $1`,
		"subscriptions": `SELECT count(*) FROM subscriptions WHERE user_id = $1`,
		"share_links":   `SELECT count(*) FROM share_links WHERE user_id = $1`,
		"workspaces":    `SELECT count(*) FROM workspaces WHERE owner_id = $1`,
	} {
		var n int
		if err := pool.QueryRow(ctx, q, alice).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s left: %d %v", table, n, err)
		}
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM magic_links WHERE email = 'alice@x.io') + (SELECT count(*) FROM workspace_invites WHERE email = 'alice@x.io')`).Scan(&n)
	if n != 0 {
		t.Errorf("links/invites left: %d", n)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor_id = $1 AND action = 'account.delete' AND target_email IS NULL`, alice).Scan(&n)
	if n != 1 {
		t.Errorf("audit: %d", n)
	}
	if code, _ := do(bob, "GET", "/api/account/export", nil); code != 200 {
		t.Fatalf("bob untouched: %d", code)
	}
}
