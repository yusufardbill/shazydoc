package publish_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/publish"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

func TestPublish(t *testing.T) {
	pool := testdb.Open(t, "publish_test")
	ctx := context.Background()
	alice := testdb.User(t, pool, "alice@x.io")
	bob := testdb.User(t, pool, "bob@x.io")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	setNote := func(user, id, text string) {
		t.Helper()
		exec(`INSERT INTO notes (user_id, id, content_md, updated_at, version) VALUES ($1, $2, $3, now(), 1)
			ON CONFLICT (user_id, id) DO UPDATE SET content_md = EXCLUDED.content_md`, user, id, text)
	}
	setImage := func(user, id string) {
		t.Helper()
		exec(`INSERT INTO images (user_id, id, mime, size, data, created_at) VALUES ($1, $2, 'image/gif', 7, 'GIF89a!', now() - interval '1 day')`, user, id)
	}
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}

	var plan atomic.Bool
	plan.Store(true)
	var hookStatus, hookCalls atomic.Int32
	hookStatus.Store(200)
	var hookBody atomic.Value
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hookCalls.Add(1)
		b, _ := io.ReadAll(r.Body)
		hookBody.Store(r.Method + " " + r.URL.Path + " " + r.Header.Get("X-GitHub-Event") + " " + string(b))
		w.WriteHeader(int(hookStatus.Load()))
	}))
	defer hook.Close()
	// The hook is saved as https://hooks.example/…, and dialed at the test server.
	client := hook.Client()
	client.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"
	client.Transport = rewrite{to: strings.TrimPrefix(hook.URL, "https://"), next: client.Transport}

	auth := func(w http.ResponseWriter, r *http.Request, _ bool) (identity.Identity, bool) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
		}
		return identity.Identity{UserID: id}, id != ""
	}
	h := publish.New(pool, publish.Config{
		Auth: auth,
		CanPublish: func(_ context.Context, id identity.Identity) (bool, error) {
			return id.UserID == alice && plan.Load(), nil
		},
		ClientIP:   func(*http.Request) string { return "203.0.113.9" },
		PublicURL:  "https://note.example",
		HookClient: client,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	send := func(header, value, method, path string, body any) (int, http.Header, string) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		if value != "" {
			req.Header.Set(header, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b)
	}
	do := func(user, method, path string, body any) (int, string) {
		t.Helper()
		code, _, b := send("X-Test-User", user, method, path, body)
		return code, b
	}
	want := func(what string, code, wantCode int, body string, parts ...string) {
		t.Helper()
		if code != wantCode {
			t.Fatalf("%s: got %d, want %d: %s", what, code, wantCode, body)
		}
		for _, p := range parts {
			if !strings.Contains(body, p) {
				t.Fatalf("%s: %q is missing in %s", what, p, body)
			}
		}
	}

	// ---------- sites ----------

	code, b := do(bob, "POST", "/api/sites", map[string]any{"name": "bob.example"})
	want("no plan", code, 403, b)
	code, b = do(alice, "POST", "/api/sites", map[string]any{"name": " "})
	want("no name", code, 400, b)
	code, b = do(alice, "POST", "/api/sites", map[string]any{"name": "x", "hook_url": "https://169.254.169.254/"})
	want("private hook", code, 400, b)
	newSite := func(name string) (id, secret string) {
		t.Helper()
		code, b := do(alice, "POST", "/api/sites", map[string]any{"name": name})
		want("create site", code, 201, b)
		var out struct {
			Site   publish.Site `json:"site"`
			Secret string       `json:"secret"`
		}
		if err := json.Unmarshal([]byte(b), &out); err != nil || !strings.HasPrefix(out.Secret, "shz_site_") {
			t.Fatalf("create site: %v %s", err, b)
		}
		return out.Site.ID, out.Secret
	}
	site, secret := newSite("shaziadev.id")
	other, otherSecret := newSite("other.example")
	get := func(tok, path string) (int, string) {
		t.Helper()
		code, _, b := send("Authorization", "Bearer "+tok, "GET", "/api/content/v1/"+path, nil)
		return code, b
	}
	code, b = get(secret, "articles")
	want("empty site", code, 200, b, `"articles":[]`, `"site":"shaziadev.id"`)

	// ---------- publish ----------

	shown, unused, bobs := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	text := "---\nowner: internal\n---\n# First post\n\nHello **world**.\n\n![shot](img:" + shown + ")\n\n#blog\n"
	setNote(alice, "note-aaaa-1", text)
	setNote(bob, "note-bbbb-1", "# Bob's")
	setImage(alice, unused)
	setImage(bob, bobs)
	put := func(user, site, note string, in map[string]any) (int, string) {
		t.Helper()
		return do(user, "PUT", "/api/sites/"+site+"/articles/"+note, in)
	}
	in := func(slug, text string, more ...string) map[string]any {
		m := map[string]any{"slug": slug, "content_sha256": hash(text), "published_on": "2026-12-01"}
		for i := 0; i < len(more); i += 2 {
			m[more[i]] = more[i+1]
		}
		return m
	}
	code, b = put(alice, site, "note-aaaa-1", in("first-post", text))
	want("picture not synced", code, 409, b, "picture")
	setImage(alice, shown)
	for what, bad := range map[string]map[string]any{
		"slug":        in("First Post", text),
		"slug dashes": in("a--b", text),
		"future":      in("first-post", text, "published_on", time.Now().AddDate(0, 0, 3).Format(time.DateOnly)),
		"date":        in("first-post", text, "published_on", "yesterday"),
		"cover":       in("first-post", text, "cover", unused),
	} {
		code, b = put(alice, site, "note-aaaa-1", bad)
		want("bad "+what, code, 400, b)
	}
	code, b = put(alice, site, "note-aaaa-1", in("first-post", "an older text"))
	want("note changed elsewhere", code, 409, b, "nothing was published")
	code, b = put(alice, site, "note-bbbb-1", in("bobs", "# Bob's"))
	want("someone else's note", code, 404, b)
	code, b = put(bob, site, "note-bbbb-1", in("bobs", "# Bob's"))
	want("someone else's site, no plan", code, 403, b)
	code, b = put(alice, site, "note-aaaa-1", in("first-post", text, "cover", shown))
	want("publish", code, 200, b, `"deploy":"none"`, `"changed":false`, `"live":true`, `"slug":"first-post"`)

	code, b = get(secret, "articles")
	want("list", code, 200, b, `"title":"First post"`, `"description":"Hello world. shot"`, `"published_on":"2026-12-01"`, `"tags":["blog"]`,
		`"url":"https://note.example/api/content/v1/images/`+shown+`"`)
	if strings.Contains(b, "content_md") {
		t.Fatalf("the list holds the text: %s", b)
	}
	code, b = get(secret, "articles/first-post")
	want("article", code, 200, b, `"content_md":"Hello **world**.\n\n![shot](img:`+shown+`)"`, `"mime":"image/gif"`)
	for _, private := range []string{"internal", "note-aaaa-1", alice, "alice@"} {
		if strings.Contains(b, private) {
			t.Fatalf("%q is public: %s", private, b)
		}
	}
	code, hd, b := send("Authorization", "Bearer "+secret, "GET", "/api/content/v1/images/"+shown, nil)
	want("image", code, 200, b, "GIF89a!")
	if hd.Get("Content-Type") != "image/gif" || hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("image headers: %v", hd)
	}
	for _, id := range []string{unused, bobs, "x"} {
		code, b = get(secret, "images/"+id)
		want("image not in an article", code, 404, b)
	}
	code, b = get(secret, "articles/nope")
	want("unknown slug", code, 404, b)

	// One site's token never reads another site.
	code, b = get(otherSecret, "articles")
	want("other site", code, 200, b, `"articles":[]`)
	code, b = get(otherSecret, "articles/first-post")
	want("other site's article", code, 404, b)
	code, b = get(otherSecret, "images/"+shown)
	want("other site's image", code, 404, b)

	// ---------- an edit stays a draft until it is published ----------

	edited := "# First post, edited\n\nNew text without the picture."
	setNote(alice, "note-aaaa-1", edited)
	code, b = get(secret, "articles/first-post")
	want("after an edit", code, 200, b, `"title":"First post"`, "Hello **world**")
	code, b = do(alice, "GET", "/api/sites", nil)
	want("list says changed", code, 200, b, `"changed":true`, `"can_publish":true`)
	// The published article keeps its picture although the note dropped it.
	store := notesync.NewStore(pool)
	data := []byte("GIF89a?")
	if err := store.PutImage(ctx, notesync.Personal(alice).WithQuota(billing.PaidQuota), hash(string(data)), "image/gif", data, time.Now()); err != nil {
		t.Fatal(err)
	}
	code, b = get(secret, "images/"+shown)
	want("image after cleanup", code, 200, b)
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM images WHERE id = $1`, unused).Scan(&n)
	if n != 0 {
		t.Fatal("the unused image wasn't cleaned up")
	}

	// ---------- deploy hook ----------

	code, b = do(alice, "PATCH", "/api/sites/"+site, map[string]any{"hook_url": "https://hooks.example/api/deploy/s3cret", "hook_branch": "release"})
	want("set hook", code, 200, b, `"hook_host":"hooks.example"`)
	code, b = do(alice, "GET", "/api/sites", nil)
	want("sites", code, 200, b, `"hook_branch":"release"`)
	if strings.Contains(b, "s3cret") || strings.Contains(b, secret) {
		t.Fatalf("the list shows a secret: %s", b)
	}
	code, b = put(alice, site, "note-aaaa-1", in("first-post", edited))
	want("publish the edit", code, 200, b, `"deploy":"started"`, `"changed":false`)
	if got, _ := hookBody.Load().(string); !strings.HasPrefix(got, "POST /api/deploy/s3cret push ") || !strings.Contains(got, `"ref":"refs/heads/release"`) {
		t.Fatalf("hook request: %s", got)
	}
	code, b = get(secret, "articles/first-post")
	want("the edit is live", code, 200, b, `"title":"First post, edited"`, `"images":[]`, `"published_on":"2026-12-01"`)
	hookStatus.Store(301)
	code, b = put(alice, site, "note-aaaa-1", in("first-post", edited))
	want("hook refuses", code, 200, b, `"deploy":"failed"`, "branch")
	hookStatus.Store(200)
	code, b = do(alice, "POST", "/api/sites/"+site+"/deploy", nil)
	want("rebuild", code, 200, b, `"deploy":"started"`)
	code, b = do(bob, "POST", "/api/sites/"+site+"/deploy", nil)
	want("bob rebuilds", code, 403, b)

	// ---------- slugs ----------

	setNote(alice, "note-aaaa-2", "# Second")
	code, b = put(alice, site, "note-aaaa-2", in("first-post", "# Second"))
	want("slug taken", code, 409, b, "already uses")
	code, b = put(alice, other, "note-aaaa-2", in("first-post", "# Second"))
	want("same slug on another site", code, 200, b)
	setNote(alice, "note-aaaa-4", "#only #tags\n")
	code, b = put(alice, site, "note-aaaa-4", in("untitled", "#only #tags\n"))
	want("no title", code, 400, b, "title")

	// ---------- trash, plan, tokens ----------

	exec(`UPDATE notes SET is_trashed = true WHERE id = 'note-aaaa-1'`)
	code, b = get(secret, "articles")
	want("trashed", code, 200, b, `"articles":[]`)
	code, b = do(alice, "GET", "/api/sites", nil)
	want("trashed in the owner's list", code, 200, b, `"live":false`)
	exec(`UPDATE notes SET is_trashed = false WHERE id = 'note-aaaa-1'`)

	plan.Store(false)
	for _, p := range []string{"articles", "articles/first-post", "images/" + shown} {
		code, b = get(secret, p)
		want("plan ended: "+p, code, 403, b)
	}
	calls := hookCalls.Load()
	code, b = do(alice, "DELETE", "/api/sites/"+other+"/articles/note-aaaa-2", nil)
	want("unpublish without the plan", code, 200, b)
	plan.Store(true)

	code, b = do(bob, "DELETE", "/api/sites/"+site+"/articles/note-aaaa-1", nil)
	want("bob unpublishes", code, 404, b)
	for _, m := range []string{"PATCH", "DELETE"} {
		code, b = do(bob, m, "/api/sites/"+site, map[string]any{"name": "mine"})
		want("bob "+m, code, 404, b)
	}
	if hookCalls.Load() != calls {
		t.Fatal("a refused change started a build")
	}

	code, b = do(alice, "POST", "/api/sites/"+site+"/token", nil)
	want("new token", code, 200, b)
	var rotated struct{ Secret string }
	_ = json.Unmarshal([]byte(b), &rotated)
	code, b = get(secret, "articles")
	want("old token", code, 401, b)
	code, b = get(rotated.Secret, "articles")
	want("replaced token", code, 200, b, "first-post")

	// Deleting the note forever takes its article with it.
	now := notesync.Time{Time: time.Now()}
	res, err := store.Push(ctx, notesync.Personal(alice).WithQuota(billing.PaidQuota), []notesync.Change{{
		Note: notesync.Note{ID: "note-aaaa-1", UpdatedAt: now, DeletedAt: &now, Version: 9}, BaseVersion: 1}}, time.Now())
	if err != nil || res[0].Status != notesync.Applied {
		t.Fatalf("delete note: %v %+v", err, res)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM articles WHERE note_id = 'note-aaaa-1'`).Scan(&n)
	if n != 0 {
		t.Fatal("the article outlived its note")
	}

	code, b = do(alice, "DELETE", "/api/sites/"+site, nil)
	want("delete site", code, 200, b)
	code, b = get(rotated.Secret, "articles")
	want("deleted site", code, 401, b)

	// Wrong tokens are limited per IP.
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		code, _ = get("shz_site_"+strings.Repeat("A", 43), "articles")
		limited = code == 429
	}
	if !limited {
		t.Fatal("no rate limit on wrong tokens")
	}
	code, b = get(otherSecret, "articles")
	want("a good token from the same IP", code, 200, b)
}

// rewrite sends every request to one address, keeping the URL's path.
type rewrite struct {
	to   string
	next http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.to
	return r.next.RoundTrip(req)
}
