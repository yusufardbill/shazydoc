package publish_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/publish"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

// A workspace's owner publishes its verified notes; the article keeps the
// workspace's pictures and never mixes with personal ones.
func TestPublishFromWorkspace(t *testing.T) {
	pool := testdb.Open(t, "publish_ws_test")
	ctx := context.Background()
	owner, editor := testdb.User(t, pool, "owner@x.io"), testdb.User(t, pool, "editor@x.io")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var ws string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Articles', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'editor')`, ws, owner, editor)
	srv := httptest.NewServer(publish.New(pool, publish.Config{
		Auth: func(_ http.ResponseWriter, r *http.Request, _ bool) (identity.Identity, bool) {
			return identity.Identity{UserID: r.Header.Get("X-Test-User")}, true
		},
		CanPublish: func(context.Context, identity.Identity) (bool, error) { return true, nil },
		ClientIP:   func(*http.Request) string { return "203.0.113.9" },
		PublicURL:  "https://note.example",
	}))
	defer srv.Close()
	send := func(user, tok, method, path string, body any) (int, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		req.Header.Set("X-Test-User", user)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	newSite := func(user string) (string, string) {
		t.Helper()
		_, b := send(user, "", "POST", "/api/sites", map[string]any{"name": "site"})
		var out struct {
			Site   publish.Site
			Secret string
		}
		if err := json.Unmarshal([]byte(b), &out); err != nil || out.Secret == "" {
			t.Fatalf("site: %s", b)
		}
		return out.Site.ID, out.Secret
	}
	site, secret := newSite(owner)
	editorSite, _ := newSite(editor)
	note := func(text string) {
		t.Helper()
		exec(`INSERT INTO workspace_notes (workspace_id, id, content_md, updated_at, version) VALUES ($1, 'art-00001', $2, now(), 1)
			ON CONFLICT (workspace_id, id) DO UPDATE SET content_md = EXCLUDED.content_md`, ws, text)
	}
	put := func(user, site, text string, want int, part string) {
		t.Helper()
		sum := sha256.Sum256([]byte(text))
		code, b := send(user, "", "PUT", "/api/sites/"+site+"/articles/art-00001",
			map[string]any{"slug": "hello", "workspace_id": ws, "content_sha256": hex.EncodeToString(sum[:])})
		if code != want || !strings.Contains(b, part) {
			t.Fatalf("publish: %d %s, want %d %q", code, b, want, part)
		}
	}
	read := func(path string, want int, part string) {
		t.Helper()
		if code, b := send("", secret, "GET", "/api/content/v1/"+path, nil); code != want || !strings.Contains(b, part) {
			t.Fatalf("%s: %d %s, want %d %q", path, code, b, want, part)
		}
	}

	pic := strings.Repeat("a", 64)
	body := "# Hello\n\nWords ![p](img:" + pic + ")\n"
	verified := "---\nstatus: verified\n---\n" + body
	note(body)
	put(owner, site, body, 409, "isn't verified")
	limited := "---\nstatus: verified\nroles: [backend]\n---\n" + body
	note(limited)
	put(owner, site, limited, 409, "limited to some roles")
	note(verified)
	put(editor, editorSite, verified, 403, "owner")
	// A personal picture with the same id doesn't count.
	exec(`INSERT INTO images (user_id, id, mime, size, data) VALUES ($1, $2, 'image/gif', 7, 'PERSONL')`, owner, pic)
	put(owner, site, verified, 409, "picture")
	exec(`INSERT INTO workspace_images (workspace_id, id, mime, size, data, created_at) VALUES ($1, $2, 'image/gif', 7, 'GIF89a!', now() - interval '1 day')`, ws, pic)
	put(owner, site, verified, 200, `"live":true`)
	read("articles", 200, `"slug":"hello"`)
	read("articles/hello", 200, `"mime":"image/gif"`)
	read("images/"+pic, 200, "GIF89a!")

	// An editor's change sends the note back to review. The article stays,
	// with its picture, and shows as changed.
	note("---\nstatus: needs_review\n---\n# Hello again")
	store, data := notesync.NewStore(pool), []byte("GIF89a?")
	sum := sha256.Sum256(data)
	if err := store.PutImage(ctx, notesync.Workspace(ws, owner), hex.EncodeToString(sum[:]), "image/gif", data, time.Now()); err != nil {
		t.Fatal(err)
	}
	read("articles/hello", 200, "Words")
	read("images/"+pic, 200, "GIF89a!")
	if _, b := send(owner, "", "GET", "/api/sites", nil); !strings.Contains(b, `"changed":true`) || !strings.Contains(b, `"live":true`) {
		t.Fatalf("sites: %s", b)
	}

	exec(`UPDATE workspaces SET plan = 'free' WHERE id = $1`, ws)
	put(owner, site, verified, 403, "plan has ended")
	read("articles", 200, `"slug":"hello"`)
	exec(`UPDATE workspaces SET plan = 'pro_team' WHERE id = $1`, ws)

	exec(`UPDATE workspace_notes SET is_trashed = true WHERE workspace_id = $1`, ws)
	read("articles", 200, `"articles":[]`)
	exec(`UPDATE workspace_notes SET is_trashed = false WHERE workspace_id = $1`, ws)
	now := notesync.Time{Time: time.Now()}
	res, err := store.Push(ctx, notesync.Workspace(ws, owner), []notesync.Change{{
		Note: notesync.Note{ID: "art-00001", UpdatedAt: now, DeletedAt: &now, Version: 9}, BaseVersion: 1}}, time.Now())
	if err != nil || res[0].Status != notesync.Applied {
		t.Fatalf("delete note: %v %+v", err, res)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM articles`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d articles left", n)
	}
}
