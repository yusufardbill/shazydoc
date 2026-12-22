package admin_test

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

	"github.com/yusufardbill/shazydoc/internal/admin"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

func TestAdminAPI(t *testing.T) {
	pool := testdb.Open(t, "admin_test")
	ctx := context.Background()
	boss := testdb.User(t, pool, "boss@example.com")
	alice := testdb.User(t, pool, "alice@example.com")
	bob := testdb.User(t, pool, "bob@example.com")

	auth := func(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
		id := r.Header.Get("X-Test-User")
		if id == "" || (mutation && r.Header.Get("X-CSRF-Token") != "ok") {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
			return identity.Identity{}, false
		}
		var email string
		_ = pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email)
		return identity.Identity{UserID: id, Email: email}, true
	}
	plans := billing.New(pool, billing.Fallback{RequirePlan: true})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(admin.New(pool, admin.Config{Auth: auth, Admins: billing.ParseEmails(" Boss@example.com "), Plans: plans, Log: log}))
	t.Cleanup(srv.Close)
	do := func(user, method, path string, body any, out any) int {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		if user != "" {
			req.Header.Set("X-Test-User", user)
		}
		req.Header.Set("X-CSRF-Token", "ok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if out != nil && resp.StatusCode < 300 {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s %s: %v %s", method, path, err, b)
			}
		}
		return resp.StatusCode
	}

	// Alice syncs two notes, has a device and an MCP token.
	if _, err := pool.Exec(ctx, `INSERT INTO notes (user_id, id, content_md, updated_at, version) VALUES
		($1, 'note-aaa1', 'hello', now(), 1), ($1, 'note-aaa2', 'world!', now(), 1)`, alice); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO devices (user_id, device_name) VALUES ($1, 'Chrome')`, alice); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, csrf_token, expires_at) VALUES ('\x01', $1, 'c', now() + interval '1 day')`, alice); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mcp_tokens (user_id, name, scope, token_hash, hint, expires_at)
		VALUES ($1, 'Claude', 'read', '\x02', 'abcd', now() + interval '30 days')`, alice); err != nil {
		t.Fatal(err)
	}

	// Non-admins and signed-out callers see nothing.
	for _, user := range []string{"", alice, bob} {
		if code := do(user, http.MethodGet, "/api/admin/users", nil, nil); code != http.StatusNotFound && code != http.StatusUnauthorized {
			t.Fatalf("non-admin %q got %d", user, code)
		}
		if code := do(user, http.MethodPost, "/api/admin/users/"+alice+"/sign-out", nil, nil); code != http.StatusNotFound && code != http.StatusUnauthorized {
			t.Fatalf("non-admin %q sign-out got %d", user, code)
		}
	}

	var sum admin.Summary
	if code := do(boss, http.MethodGet, "/api/admin/summary", nil, &sum); code != http.StatusOK || sum.Users != 3 || sum.SyncingUsers != 1 || sum.ActiveDevices != 1 {
		t.Fatalf("summary: %d %+v", code, sum)
	}
	var list struct {
		Users []admin.User `json:"users"`
	}
	if code := do(boss, http.MethodGet, "/api/admin/users?syncing=true", nil, &list); code != http.StatusOK || len(list.Users) != 1 {
		t.Fatalf("syncing users: %d %+v", code, list)
	}
	a := list.Users[0]
	if a.Email != "alice@example.com" || a.SyncedNotes != 2 || a.SyncedBytes != 11 || a.ActiveDevices != 1 || a.MCPTokens != 1 || a.Plan.Plan != billing.Free {
		t.Fatalf("alice: %+v", a)
	}

	// Grant, list and end a plan, reusing the CLI's rules.
	if code := do(boss, http.MethodPost, "/api/admin/plans/grant", map[string]string{"email": "alice@example.com", "plan": "gold"}, nil); code != http.StatusBadRequest {
		t.Fatalf("bad plan: %d", code)
	}
	if code := do(boss, http.MethodPost, "/api/admin/plans/grant", map[string]string{"email": "nobody@example.com", "plan": "pro_individual"}, nil); code != http.StatusBadRequest {
		t.Fatalf("no account: %d", code)
	}
	var sub admin.SubscriptionView
	if code := do(boss, http.MethodPost, "/api/admin/plans/grant", map[string]string{"email": "alice@example.com", "plan": "pro_individual", "note": "INV-1"}, &sub); code != http.StatusCreated || sub.Status != "active" {
		t.Fatalf("grant: %d %+v", code, sub)
	}
	do(boss, http.MethodGet, "/api/admin/users?q=alice", nil, &list)
	if len(list.Users) != 1 || list.Users[0].Plan.Plan != billing.ProIndividual {
		t.Fatalf("plan after grant: %+v", list.Users)
	}
	var subs struct {
		Subscriptions []admin.SubscriptionView `json:"subscriptions"`
	}
	if code := do(boss, http.MethodGet, "/api/admin/subscriptions?email=alice@example.com", nil, &subs); code != http.StatusOK || len(subs.Subscriptions) != 1 || subs.Subscriptions[0].Note != "INV-1" {
		t.Fatalf("subscriptions: %d %+v", code, subs)
	}
	var ended map[string]int
	if code := do(boss, http.MethodPost, "/api/admin/plans/end", map[string]string{"email": "alice@example.com"}, &ended); code != http.StatusOK || ended["ended"] != 1 {
		t.Fatalf("end: %d %+v", code, ended)
	}

	// Support actions.
	var res map[string]int
	if code := do(boss, http.MethodPost, "/api/admin/users/"+alice+"/revoke-mcp-tokens", nil, &res); code != http.StatusOK || res["revoked"] != 1 {
		t.Fatalf("revoke tokens: %d %+v", code, res)
	}
	if code := do(boss, http.MethodPost, "/api/admin/users/"+alice+"/sign-out", nil, &res); code != http.StatusOK || res["revoked"] != 1 {
		t.Fatalf("sign out: %d %+v", code, res)
	}
	var live int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE user_id = $1 AND revoked_at IS NULL`, alice).Scan(&live)
	if live != 0 {
		t.Fatalf("sessions still live: %d", live)
	}
	if code := do(boss, http.MethodPost, "/api/admin/users/not-a-user/sign-out", nil, nil); code != http.StatusNotFound {
		t.Fatalf("unknown user: %d", code)
	}
	// Every admin change is in the audit log with the admin as actor.
	var actions string
	_ = pool.QueryRow(ctx, `SELECT string_agg(action, ',' ORDER BY id) FROM audit_log WHERE actor_id = $1`, boss).Scan(&actions)
	if actions != "plan.grant,plan.end,admin.revoke_mcp_tokens,admin.sign_out" {
		t.Fatalf("audit: %s", actions)
	}

	// With no admins set the whole API is hidden.
	off := httptest.NewServer(admin.New(pool, admin.Config{Auth: auth, Plans: plans, Log: log}))
	t.Cleanup(off.Close)
	req, _ := http.NewRequest(http.MethodGet, off.URL+"/api/admin/summary", nil)
	req.Header.Set("X-Test-User", boss)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || strings.Contains(resp.Header.Get("Content-Type"), "html") {
		t.Fatalf("no admins: %d", resp.StatusCode)
	}
}
