package share_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/share"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

const page = "<!doctype html><title>share shell</title>"

func TestShareLinks(t *testing.T) {
	pool := testdb.Open(t, "share_test")
	ctx := context.Background()
	alice := testdb.User(t, pool, "alice@x.io")
	bob := testdb.User(t, pool, "bob@x.io")
	note := func(user, id, title, body string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO notes (user_id, id, title, content_md, updated_at, version)
			VALUES ($1, $2, $3, $4, now(), 1)`, user, id, title, body); err != nil {
			t.Fatal(err)
		}
	}
	note(alice, "note-aaaa-1", "Hello", "# Hello\n\n<script>alert(1)</script>")
	note(alice, "note-aaaa-2", "Second", "two")
	note(bob, "note-bbbb-1", "Bob's", "secret")

	var aliceCanShare atomic.Bool
	aliceCanShare.Store(true)
	auth := func(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
			return identity.Identity{}, false
		}
		var email string
		_ = pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email)
		return identity.Identity{UserID: id, Email: email}, true
	}
	h := share.New(pool, share.Config{
		Auth: auth,
		CanShare: func(_ context.Context, id identity.Identity) (bool, error) {
			return id.Email == "alice@x.io" && aliceCanShare.Load(), nil
		},
		ClientIP:  func(r *http.Request) string { return "203.0.113.9" },
		PublicURL: "https://note.example",
		Page:      []byte(page),
		ReportURL: "mailto:admin@note.example",
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	do := func(user, method, path string, body any) (int, http.Header, []byte) {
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
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, b
	}

	// Bob's plan has no sharing.
	if code, _, _ := do(bob, "POST", "/api/shares", map[string]any{"note_id": "note-bbbb-1"}); code != 403 {
		t.Fatalf("bob share: %d", code)
	}
	// Alice can't share Bob's note or an unsynced one.
	if code, _, _ := do(alice, "POST", "/api/shares", map[string]any{"note_id": "note-bbbb-1"}); code != 404 {
		t.Fatalf("other's note: %d", code)
	}
	if code, _, _ := do(alice, "POST", "/api/shares", map[string]any{"note_id": "bad id!"}); code != 400 {
		t.Fatalf("bad id: %d", code)
	}

	code, _, b := do(alice, "POST", "/api/shares", map[string]any{"note_id": "note-aaaa-1"})
	var link share.Link
	if code != 201 || json.Unmarshal(b, &link) != nil || len(link.Slug) != 22 || !link.NoIndex ||
		link.URL != "https://note.example/p/"+link.Slug || link.Title != "Hello" {
		t.Fatalf("create: %d %s", code, b)
	}
	// Sharing again gives the same link.
	code, _, b = do(alice, "POST", "/api/shares", map[string]any{"note_id": "note-aaaa-1", "noindex": false})
	var again share.Link
	_ = json.Unmarshal(b, &again)
	if code != 200 || again.Slug != link.Slug {
		t.Fatalf("again: %d %s", code, b)
	}

	// Public view: content as data, never markup from the server.
	code, hd, b := do("", "GET", "/p/"+link.Slug, nil)
	if code != 200 || string(b) != page || hd.Get("X-Robots-Tag") == "" || hd.Get("Cache-Control") != "no-store" {
		t.Fatalf("page: %d %v %s", code, hd, b)
	}
	code, _, b = do("", "GET", "/api/p/"+link.Slug, nil)
	var pub struct{ Title, ContentMD, ReportURL string }
	_ = json.Unmarshal(b, &struct {
		Title     *string `json:"title"`
		ContentMD *string `json:"content_md"`
		ReportURL *string `json:"report_url"`
	}{&pub.Title, &pub.ContentMD, &pub.ReportURL})
	if code != 200 || pub.Title != "Hello" || !strings.Contains(pub.ContentMD, "<script>") || pub.ReportURL == "" {
		t.Fatalf("json: %d %s", code, b)
	}
	if strings.Contains(string(b), "user_id") || strings.Contains(string(b), "alice@") {
		t.Fatalf("public JSON leaks owner: %s", b)
	}

	// Role-only blocks (and their pictures) and the frontmatter stay private.
	hidden := strings.Repeat("d", 64)
	if _, err := pool.Exec(ctx, `UPDATE notes SET title = 'SECRET', content_md = $3 WHERE user_id = $1 AND id = $2`, alice, "note-aaaa-1",
		"---\nowner: internal-name\n---\n<!-- role:backend-only -->\n# SECRET\n![x](img:"+hidden+")\n<!-- /role:backend-only -->\n# Hello\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO images (user_id, id, mime, size, data) VALUES ($1, $2, 'image/gif', 7, 'GIF89a!')`, alice, hidden); err != nil {
		t.Fatal(err)
	}
	code, _, b = do("", "GET", "/api/p/"+link.Slug, nil)
	if code != 200 || !strings.Contains(string(b), `"title":"Hello"`) || strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "internal-name") {
		t.Fatalf("private parts are public: %d %s", code, b)
	}
	if code, _, _ := do("", "GET", "/api/p/"+link.Slug+"/images/"+hidden, nil); code != 404 {
		t.Fatalf("image in a role-only block: %d", code)
	}

	// Images: only those the shared note shows, from the maker's images.
	shown, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, id := range []string{shown, other} {
		if _, err := pool.Exec(ctx, `INSERT INTO images (user_id, id, mime, size, data) VALUES ($1, $2, 'image/gif', 7, 'GIF89a!')`, alice, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE notes SET content_md = content_md || '\n![shot](img:' || $2 || ')' WHERE user_id = $1 AND id = 'note-aaaa-1'`, alice, shown); err != nil {
		t.Fatal(err)
	}
	if code, hd, b := do("", "GET", "/api/p/"+link.Slug+"/images/"+shown, nil); code != 200 || string(b) != "GIF89a!" ||
		hd.Get("Content-Type") != "image/gif" || hd.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("shared image: %d %v %s", code, hd, b)
	}
	if code, _, _ := do("", "GET", "/api/p/"+link.Slug+"/images/"+other, nil); code != 404 {
		t.Fatalf("image not in the note: %d", code)
	}

	// Indexing can be allowed.
	if code, _, _ := do(alice, "PATCH", "/api/shares/"+link.Slug, map[string]any{"noindex": false}); code != 200 {
		t.Fatalf("patch: %d", code)
	}
	if _, hd, _ := do("", "GET", "/p/"+link.Slug, nil); hd.Get("X-Robots-Tag") != "" {
		t.Fatal("noindex still set")
	}
	// Bob can't touch Alice's link.
	if code, _, _ := do(bob, "DELETE", "/api/shares/"+link.Slug, nil); code != 404 {
		t.Fatalf("bob revoke: %d", code)
	}

	// Trashed note: link pauses (same 404), list shows it not live.
	_, _ = pool.Exec(ctx, `UPDATE notes SET is_trashed = true WHERE id = 'note-aaaa-1'`)
	if code, hd, _ := do("", "GET", "/p/"+link.Slug, nil); code != 404 || hd.Get("X-Robots-Tag") == "" {
		t.Fatalf("trashed: %d", code)
	}
	code, _, b = do(alice, "GET", "/api/shares", nil)
	if code != 200 || !strings.Contains(string(b), `"live":false`) {
		t.Fatalf("list: %d %s", code, b)
	}
	_, _ = pool.Exec(ctx, `UPDATE notes SET is_trashed = false WHERE id = 'note-aaaa-1'`)

	// Plan ends: link pauses; plan back: works again.
	aliceCanShare.Store(false)
	if code, _, _ := do("", "GET", "/api/p/"+link.Slug, nil); code != 404 {
		t.Fatalf("plan ended: %d", code)
	}
	code, _, b = do(alice, "GET", "/api/shares", nil)
	if code != 200 || !strings.Contains(string(b), `"can_share":false`) {
		t.Fatalf("list after plan end: %d %s", code, b)
	}
	aliceCanShare.Store(true)
	if code, _, _ := do("", "GET", "/api/p/"+link.Slug, nil); code != 200 {
		t.Fatalf("plan back: %d", code)
	}

	// Revoke: gone for good; sharing again makes a new slug.
	if code, _, _ := do(alice, "DELETE", "/api/shares/"+link.Slug, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _, _ := do("", "GET", "/p/"+link.Slug, nil); code != 404 {
		t.Fatalf("revoked page: %d", code)
	}
	if code, _, _ := do("", "GET", "/api/p/"+link.Slug+"/images/"+shown, nil); code != 404 {
		t.Fatalf("revoked image: %d", code)
	}
	code, _, b = do(alice, "POST", "/api/shares", map[string]any{"note_id": "note-aaaa-1"})
	var fresh share.Link
	_ = json.Unmarshal(b, &fresh)
	if code != 201 || fresh.Slug == link.Slug {
		t.Fatalf("reshare: %d %s", code, b)
	}
	for _, p := range []string{"/p/short", "/p/" + strings.Repeat("A", 22), "/api/p/x", "/p/"} {
		if code, _, _ := do("", "GET", p, nil); code != 404 {
			t.Fatalf("%s: %d", p, code)
		}
	}
	var audits int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor_id = $1 AND action LIKE 'share.%'`, alice).Scan(&audits)
	if audits != 4 { // create, update, revoke, create
		t.Fatalf("audit rows: %d", audits)
	}

	// Public views are rate limited per IP.
	limited := false
	for i := 0; i < 130 && !limited; i++ {
		code, _, _ := do("", "GET", "/api/p/"+fresh.Slug, nil)
		limited = code == 429
	}
	if !limited {
		t.Fatal("no rate limit on public views")
	}
}
