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
	"testing"

	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/share"
	"github.com/yusufardbill/shazydoc/internal/testdb"
	"github.com/yusufardbill/shazydoc/internal/workspace"
)

func TestWorkspaceShareLinks(t *testing.T) {
	pool := testdb.Open(t, "share_ws_test")
	ctx := context.Background()
	owner := testdb.User(t, pool, "owner@x.io")
	editor := testdb.User(t, pool, "editor@x.io")
	viewer := testdb.User(t, pool, "viewer@x.io")
	outsider := testdb.User(t, pool, "out@x.io")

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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Personal plans have no sharing: workspace links go by the workspace's plan.
	sh := share.New(pool, share.Config{Auth: auth, PublicURL: "https://note.example", Page: []byte(page), Log: log,
		CanShare: func(context.Context, identity.Identity) (bool, error) { return false, nil }})
	ws := workspace.New(pool, workspace.Config{Auth: auth, PublicURL: "https://note.example", Log: log,
		CanSync: func(context.Context, identity.Identity) (bool, error) { return true, nil },
		Mail:    func(context.Context, string, string, string) error { return nil }})
	mux := http.NewServeMux()
	mux.Handle("/api/shares", sh)
	mux.Handle("/api/shares/", sh)
	mux.Handle("/api/p/", sh)
	mux.Handle("/p/", sh)
	mux.Handle("/api/workspaces", ws)
	mux.Handle("/api/workspaces/", ws)
	mux.Handle("/api/invites/", ws)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	do := func(user, method, path string, body any) (int, []byte) {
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
		return resp.StatusCode, b
	}
	must := func(want int, user, method, path string, body, out any) {
		t.Helper()
		code, b := do(user, method, path, body)
		if code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, code, b, want)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var w workspace.Workspace
	must(201, owner, "POST", "/api/workspaces", map[string]string{"name": "Team"}, &w)
	if w.ShareRole != "owner" || !w.CanShare {
		t.Fatalf("new workspace: %+v", w)
	}
	for _, m := range []struct{ id, email, role string }{{editor, "editor@x.io", "editor"}, {viewer, "viewer@x.io", "viewer"}} {
		var inv workspace.Invite
		must(201, owner, "POST", "/api/workspaces/"+w.ID+"/invites", map[string]string{"email": m.email, "role": m.role}, &inv)
		must(200, m.id, "POST", "/api/invites/"+inv.ID+"/accept", nil, nil)
	}
	note := func(id, body string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO workspace_notes (workspace_id, id, title, content_md, updated_at, version)
			VALUES ($1, $2, 'x', $3, now(), 1)`, w.ID, id, body); err != nil {
			t.Fatal(err)
		}
	}
	note("wsnote-0001", "---\nstatus: verified\nowner: internal-name\n---\n# Plan\n\nPublic part.\n<!-- role:backend-only -->\nDB password rotation\n<!-- /role:backend-only -->\nEnd.")
	note("wsnote-0002", "---\nstatus: verified\n---\n# Two")
	note("wsnote-0003", "---\nstatus: verified\n---\n# Three")
	note("wsnote-0004", "# Draft")
	note("wsnote-0005", "---\nstatus: verified\nroles: [backend]\n---\n# Backend only")
	create := func(user, id string) (int, share.Link) {
		t.Helper()
		code, b := do(user, "POST", "/api/shares", map[string]any{"note_id": id, "workspace_id": w.ID})
		var l share.Link
		_ = json.Unmarshal(b, &l)
		return code, l
	}
	public := func(slug string) (int, string) {
		t.Helper()
		code, b := do("", "GET", "/api/p/"+slug, nil)
		return code, string(b)
	}

	// Owners only by default: editors, viewers and outsiders can't share.
	for _, u := range []string{editor, viewer} {
		if code, _ := create(u, "wsnote-0001"); code != 403 {
			t.Fatalf("share as non-owner: %d", code)
		}
	}
	if code, _ := create(outsider, "wsnote-0001"); code != 404 {
		t.Fatalf("outsider: %d", code)
	}
	code, link := create(owner, "wsnote-0001")
	if code != 201 || link.WorkspaceID != w.ID || !link.Live || link.CreatedBy != "owner@x.io" || !link.CanManage {
		t.Fatalf("owner share: %d %+v", code, link)
	}
	// The public page leaves out role-only blocks.
	code, body := public(link.Slug)
	if code != 200 || !strings.Contains(body, "Public part.") || strings.Contains(body, "password") || !strings.Contains(body, `"title":"Plan"`) {
		t.Fatalf("public: %d %s", code, body)
	}
	if strings.Contains(body, "internal-name") || strings.Contains(body, "status:") {
		t.Fatalf("frontmatter is public: %s", body)
	}

	// Only verified notes that aren't limited to some roles can be shared.
	for id, want := range map[string]string{"wsnote-0004": "verified", "wsnote-0005": "roles"} {
		code, b := do(owner, "POST", "/api/shares", map[string]any{"note_id": id, "workspace_id": w.ID})
		if code != 409 || !strings.Contains(string(b), want) {
			t.Fatalf("share %s: %d %s", id, code, b)
		}
	}
	// A link pauses while its note isn't verified, page and pictures too, and
	// comes back with the next verification.
	img := strings.Repeat("c", 64)
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_images (workspace_id, id, mime, size, data) VALUES ($1, $2, 'image/gif', 7, 'GIF89a!')`, w.ID, img); err != nil {
		t.Fatal(err)
	}
	setStatus := func(from, to string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE workspace_notes SET content_md = replace(content_md, $1, $2) WHERE id = 'wsnote-0001'`, from, to); err != nil {
			t.Fatal(err)
		}
	}
	setStatus("End.", "![p](img:"+img+")")
	paths := []string{"/api/p/" + link.Slug, "/p/" + link.Slug, "/api/p/" + link.Slug + "/images/" + img}
	for _, st := range []struct {
		from, to string
		code     int
	}{{"status: verified", "status: needs_review", 404}, {"status: needs_review", "status: verified", 200},
		{"status: verified", "status: verified\nroles: [backend]", 404}, {"\nroles: [backend]", "", 200}} {
		setStatus(st.from, st.to)
		for _, p := range paths {
			if code, _ := do("", "GET", p, nil); code != st.code {
				t.Fatalf("%q: %s is %d, want %d", st.to, p, code, st.code)
			}
		}
		// The members see why: sharing again returns the same link.
		code, l := create(owner, "wsnote-0001")
		if code != 200 || l.Slug != link.Slug || l.Live != (st.code == 200) || (l.Paused == "") != l.Live {
			t.Fatalf("%q: link %d %+v", st.to, code, l)
		}
	}

	// Only the owner changes the setting; viewers never share.
	if code, _ := do(editor, "PATCH", "/api/workspaces/"+w.ID, map[string]string{"share_role": "editor"}); code != 403 {
		t.Fatalf("editor changes setting: %d", code)
	}
	if code, _ := do(owner, "PATCH", "/api/workspaces/"+w.ID, map[string]string{"share_role": "viewer"}); code != 400 {
		t.Fatalf("bad setting: %d", code)
	}
	must(200, owner, "PATCH", "/api/workspaces/"+w.ID, map[string]string{"share_role": "editor"}, nil)
	if code, _ := create(viewer, "wsnote-0002"); code != 403 {
		t.Fatalf("viewer: %d", code)
	}
	// One link per note: the editor gets the owner's link back, and can't stop it.
	code, same := create(editor, "wsnote-0001")
	if code != 200 || same.Slug != link.Slug || same.CanManage {
		t.Fatalf("editor reshare: %d %+v", code, same)
	}
	if code, _ := do(editor, "DELETE", "/api/shares/"+link.Slug, nil); code != 404 {
		t.Fatalf("editor stops owner's link: %d", code)
	}
	code, el := create(editor, "wsnote-0002")
	if code != 201 || !el.CanManage {
		t.Fatalf("editor share: %d %+v", code, el)
	}
	// Workspace links never show in the personal list.
	var personal struct{ Links []share.Link }
	must(200, owner, "GET", "/api/shares", nil, &personal)
	if len(personal.Links) != 0 {
		t.Fatalf("personal list: %+v", personal.Links)
	}
	// The owner sees every link; the editor only their own; a viewer none.
	var list struct {
		Links    []share.Link `json:"links"`
		CanShare bool         `json:"can_share"`
	}
	must(200, owner, "GET", "/api/shares?workspace_id="+w.ID, nil, &list)
	if len(list.Links) != 2 || !list.CanShare {
		t.Fatalf("owner list: %+v", list)
	}
	must(200, editor, "GET", "/api/shares?workspace_id="+w.ID, nil, &list)
	if len(list.Links) != 1 || list.Links[0].Slug != el.Slug {
		t.Fatalf("editor list: %+v", list)
	}
	must(200, viewer, "GET", "/api/shares?workspace_id="+w.ID, nil, &list)
	if len(list.Links) != 0 || list.CanShare {
		t.Fatalf("viewer list: %+v", list)
	}
	if code, _ := do(outsider, "GET", "/api/shares?workspace_id="+w.ID, nil); code != 404 {
		t.Fatalf("outsider list: %d", code)
	}

	// Trash pauses a link; restore brings it back.
	_, _ = pool.Exec(ctx, `UPDATE workspace_notes SET is_trashed = true WHERE id = 'wsnote-0002'`)
	if code, _ := public(el.Slug); code != 404 {
		t.Fatalf("trashed: %d", code)
	}
	_, _ = pool.Exec(ctx, `UPDATE workspace_notes SET is_trashed = false WHERE id = 'wsnote-0002'`)
	if code, _ := public(el.Slug); code != 200 {
		t.Fatalf("restored: %d", code)
	}

	// The workspace's plan ends: every link pauses.
	_, _ = pool.Exec(ctx, `UPDATE workspaces SET plan = 'free' WHERE id = $1`, w.ID)
	if code, _ := public(link.Slug); code != 404 {
		t.Fatalf("plan ended: %d", code)
	}
	if code, _ := create(owner, "wsnote-0003"); code != 403 {
		t.Fatalf("share on ended plan: %d", code)
	}
	_, _ = pool.Exec(ctx, `UPDATE workspaces SET plan = 'pro_team' WHERE id = $1`, w.ID)

	// Back to owners only: the editor's link stops for good, the owner's stays.
	must(200, owner, "PATCH", "/api/workspaces/"+w.ID, map[string]string{"share_role": "owner"}, nil)
	if code, _ := public(el.Slug); code != 404 {
		t.Fatalf("editor link after setting: %d", code)
	}
	if code, _ := public(link.Slug); code != 200 {
		t.Fatalf("owner link after setting: %d", code)
	}
	must(200, owner, "PATCH", "/api/workspaces/"+w.ID, map[string]string{"share_role": "editor"}, nil)
	if code, _ := public(el.Slug); code != 404 {
		t.Fatal("a stopped link came back")
	}

	// Demoted to viewer, or removed: their links stop.
	_, el = create(editor, "wsnote-0002")
	must(200, owner, "PATCH", "/api/workspaces/"+w.ID+"/members/"+editor, map[string]string{"role": "viewer"}, nil)
	if code, _ := public(el.Slug); code != 404 {
		t.Fatalf("demoted: %d", code)
	}
	must(200, owner, "PATCH", "/api/workspaces/"+w.ID+"/members/"+editor, map[string]string{"role": "editor"}, nil)
	_, el = create(editor, "wsnote-0002")
	if code, _ := public(el.Slug); code != 200 {
		t.Fatalf("new editor link: %d", code)
	}
	must(200, owner, "DELETE", "/api/workspaces/"+w.ID+"/members/"+editor, nil, nil)
	if code, _ := public(el.Slug); code != 404 {
		t.Fatalf("removed: %d", code)
	}

	// The owner stops their own link.
	must(200, owner, "DELETE", "/api/shares/"+link.Slug, nil, nil)
	if code, _ := public(link.Slug); code != 404 {
		t.Fatalf("stopped: %d", code)
	}

	// Audit: creates and the stop are in the workspace's log.
	var creates, revokes, settings int
	_ = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'share.create'), count(*) FILTER (WHERE action = 'share.revoke'),
		count(*) FILTER (WHERE action = 'workspace.share_setting') FROM audit_log WHERE workspace_id = $1`, w.ID).Scan(&creates, &revokes, &settings)
	if creates != 4 || revokes != 1 || settings != 3 {
		t.Fatalf("audit: creates %d revokes %d settings %d", creates, revokes, settings)
	}
}
