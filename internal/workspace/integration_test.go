package workspace_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/db"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/workspace"
)

// Own schema, so these tests can run next to other packages' tests.
const testSchema = "workspace_test"

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	srv   *httptest.Server
	mu    sync.Mutex
	mails []string // recipients
}

func setup(t *testing.T) *env {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := db.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = admin.Exec(ctx, `DROP SCHEMA IF EXISTS `+testSchema+` CASCADE; CREATE SCHEMA `+testSchema)
	admin.Close()
	if err != nil {
		t.Fatal(err)
	}
	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	pool, err := db.Open(ctx, dbURL+sep+"search_path="+testSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pool: pool}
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Personal sync and team workspaces are refused for "nosync@" accounts.
	canSync := func(_ context.Context, id identity.Identity) (bool, error) {
		return !strings.HasPrefix(id.Email, "nosync@"), nil
	}
	mux := http.NewServeMux()
	mux.Handle("/api/sync/", notesync.New(pool, auth, notesync.Allow(canSync), log))
	ws := workspace.New(pool, workspace.Config{
		Auth: auth, CanSync: canSync,
		TeamAllowed: func(id identity.Identity) bool { return !strings.HasPrefix(id.Email, "solo@") },
		Mail: func(_ context.Context, to, _, _ string) error {
			e.mu.Lock()
			e.mails = append(e.mails, to)
			e.mu.Unlock()
			return nil
		},
		PublicURL: "https://note.example", Log: log,
	})
	mux.Handle("/api/workspaces", ws)
	mux.Handle("/api/workspaces/", ws)
	mux.Handle("/api/invites/", ws)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) user(email string) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO users (email) VALUES ($1) RETURNING id::text`, email).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) do(user, method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	req.Header.Set("X-CSRF-Token", "ok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// must runs a request and decodes the answer, failing on another status.
func (e *env) must(want int, user, method, path string, body, out any) {
	e.t.Helper()
	code, b := e.do(user, method, path, body)
	if code != want {
		e.t.Fatalf("%s %s: got %d %s, want %d", method, path, code, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) create(owner, name string) workspace.Workspace {
	e.t.Helper()
	var ws workspace.Workspace
	e.must(http.StatusCreated, owner, http.MethodPost, "/api/workspaces", map[string]string{"name": name}, &ws)
	return ws
}

func (e *env) invite(owner, ws, email, role string) workspace.Invite {
	e.t.Helper()
	var inv workspace.Invite
	e.must(http.StatusCreated, owner, http.MethodPost, "/api/workspaces/"+ws+"/invites",
		map[string]string{"email": email, "role": role}, &inv)
	return inv
}

// join invites a new user and has them accept; it returns their id.
func (e *env) join(owner, ws, email, role string) string {
	e.t.Helper()
	u := e.user(email)
	inv := e.invite(owner, ws, email, role)
	e.must(http.StatusOK, u, http.MethodPost, "/api/invites/"+inv.ID+"/accept", nil, nil)
	return u
}

func change(id, content string, at time.Time, version, base int) notesync.Change {
	return notesync.Change{Note: notesync.Note{ID: id, Title: content, ContentMD: content,
		UpdatedAt: notesync.Time{Time: at}, Version: version}, BaseVersion: base}
}

type pushResp struct {
	Results []notesync.Result `json:"results"`
}

type pullResp struct {
	Notes  []notesync.Note `json:"notes"`
	Cursor int64           `json:"cursor"`
}

func (e *env) push(user, ws string, changes ...notesync.Change) (int, pushResp) {
	e.t.Helper()
	code, b := e.do(user, http.MethodPost, "/api/sync/push?workspace="+ws, map[string]any{"notes": changes})
	var r pushResp
	_ = json.Unmarshal(b, &r)
	return code, r
}

func (e *env) pull(user, ws string) (int, pullResp) {
	e.t.Helper()
	code, b := e.do(user, http.MethodGet, "/api/sync/pull?cursor=0&workspace="+ws, nil)
	var r pullResp
	_ = json.Unmarshal(b, &r)
	return code, r
}

func (e *env) auditActions(ws string) []string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT action FROM audit_log WHERE workspace_id = $1 ORDER BY id`, ws)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		out = append(out, a)
	}
	return out
}

const noteA = "aaaaaaaa-1111-4111-8111-111111111111"

func TestRolesOnWorkspaceSync(t *testing.T) {
	e := setup(t)
	owner := e.user("owner@example.com")
	ws := e.create(owner, "Team notes")
	if ws.Role != workspace.RoleOwner || ws.Plan != workspace.PlanProTeam || !ws.CanInvite {
		t.Fatalf("new workspace: %+v", ws)
	}
	editor := e.join(owner, ws.ID, "editor@example.com", workspace.RoleEditor)
	viewer := e.join(owner, ws.ID, "viewer@example.com", workspace.RoleViewer)
	stranger := e.user("stranger@example.com")
	now := time.Now().UTC().Truncate(time.Millisecond)

	// Editor writes; the server stamps the note with the workspace id even
	// when the client sends another one.
	c := change(noteA, "plan", now, 1, 0)
	other := "bbbbbbbb-2222-4222-8222-222222222222"
	c.WorkspaceID = &other
	if code, r := e.push(editor, ws.ID, c); code != http.StatusOK || r.Results[0].Status != notesync.Applied {
		t.Fatalf("editor push: %d %+v", code, r)
	}
	code, p := e.pull(viewer, ws.ID)
	if code != http.StatusOK || len(p.Notes) != 1 || p.Notes[0].WorkspaceID == nil || *p.Notes[0].WorkspaceID != ws.ID {
		t.Fatalf("viewer pull: %d %+v", code, p)
	}

	// Viewer can't write.
	if code, _ := e.push(viewer, ws.ID, change("cccccccc-3333-4333-8333-333333333333", "x", now, 1, 0)); code != http.StatusForbidden {
		t.Fatalf("viewer push: got %d, want 403", code)
	}
	// Strangers and made-up workspace ids get 404, never the data (IDOR).
	if code, _ := e.pull(stranger, ws.ID); code != http.StatusNotFound {
		t.Fatalf("stranger pull: %d", code)
	}
	if code, _ := e.push(stranger, ws.ID, change("dddddddd-4444-4444-8444-444444444444", "x", now, 1, 0)); code != http.StatusNotFound {
		t.Fatalf("stranger push: %d", code)
	}
	if code, _ := e.pull(owner, "not-a-uuid"); code != http.StatusNotFound {
		t.Fatalf("bad id: %d", code)
	}
	// Workspace notes don't leak into the members' personal scope.
	code, b := e.do(editor, http.MethodGet, "/api/sync/pull?cursor=0", nil)
	if code != http.StatusOK || strings.Contains(string(b), noteA) {
		t.Fatalf("personal pull: %d %s", code, b)
	}

	// Only the owner deletes forever, and it's audited.
	tomb := change(noteA, "", now.Add(time.Second), 2, 1)
	tomb.DeletedAt = &notesync.Time{Time: now.Add(time.Second)}
	if _, r := e.push(editor, ws.ID, tomb); r.Results[0].Status != notesync.Rejected {
		t.Fatalf("editor tombstone: %+v", r)
	}
	if _, r := e.push(owner, ws.ID, tomb); r.Results[0].Status != notesync.Applied {
		t.Fatalf("owner tombstone: %+v", r)
	}
	acts := e.auditActions(ws.ID)
	if acts[len(acts)-1] != "note.delete_forever" {
		t.Fatalf("audit: %v", acts)
	}
	// An editor's old offline copy pushed after that doesn't bring it back.
	if _, r := e.push(editor, ws.ID, change(noteA, "plan, edited offline", now.Add(time.Minute), 5, 1)); r.Results[0].Status != notesync.ServerWon || r.Results[0].Note.DeletedAt == nil {
		t.Fatalf("stale copy after delete forever: %+v", r.Results[0])
	}
	if _, p := e.pull(viewer, ws.ID); len(p.Notes) != 1 || p.Notes[0].DeletedAt == nil {
		t.Fatalf("viewer still sees the delete: %+v", p.Notes)
	}

	// Removing a member ends their access at once.
	e.must(http.StatusOK, owner, http.MethodDelete, "/api/workspaces/"+ws.ID+"/members/"+editor, nil, nil)
	if code, _ := e.pull(editor, ws.ID); code != http.StatusNotFound {
		t.Fatalf("removed member pull: %d", code)
	}
	// Demoting to viewer takes write access away.
	e.must(http.StatusOK, owner, http.MethodPatch, "/api/workspaces/"+ws.ID+"/members/"+viewer, map[string]string{"role": "editor"}, nil)
	if code, _ := e.push(viewer, ws.ID, change("eeeeeeee-5555-4555-8555-555555555555", "y", now, 1, 0)); code != http.StatusOK {
		t.Fatalf("promoted push: %d", code)
	}
	e.must(http.StatusOK, owner, http.MethodPatch, "/api/workspaces/"+ws.ID+"/members/"+viewer, map[string]string{"role": "viewer"}, nil)
	if code, _ := e.push(viewer, ws.ID, change("ffffffff-6666-4666-8666-666666666666", "z", now, 1, 0)); code != http.StatusForbidden {
		t.Fatalf("demoted push: %d", code)
	}
}

func TestMembershipManagement(t *testing.T) {
	e := setup(t)
	owner := e.user("owner@example.com")
	ws := e.create(owner, "Team")
	editor := e.join(owner, ws.ID, "editor@example.com", workspace.RoleEditor)

	// The list counts open AI proposals for owners and editors, never viewers.
	viewer := e.join(owner, ws.ID, "viewer@example.com", workspace.RoleViewer)
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, author_type)
		VALUES ($1, 'n1', 'mismatch', 1, 'ai-agent'), ($1, 'n2', 'mismatch', 1, 'ai-agent')`, ws.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, author_type, status)
		VALUES ($1, 'n3', 'mismatch', 1, 'ai-agent', 'resolved')`, ws.ID); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]int{owner: 2, editor: 2, viewer: 0} {
		var l workspace.List
		e.must(http.StatusOK, user, http.MethodGet, "/api/workspaces", nil, &l)
		if len(l.Workspaces) != 1 || l.Workspaces[0].ReviewOpen != want {
			t.Fatalf("review_open for %s: %+v", user, l.Workspaces)
		}
	}
	// Removing a member also ends what their AI apps may do here, so it doesn't
	// come back if they're invited again.
	if _, err := e.pool.Exec(context.Background(), `WITH t AS (INSERT INTO mcp_tokens (user_id, name, token_hash, hint, expires_at)
			VALUES ($1, 'app', 'x', 'x', now() + interval '1 day') RETURNING id)
		INSERT INTO mcp_workspace_access (token_id, workspace_id, access) SELECT id, $2, 'read' FROM t`, viewer, ws.ID); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusOK, owner, http.MethodDelete, "/api/workspaces/"+ws.ID+"/members/"+viewer, nil, nil)
	var left int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM mcp_workspace_access`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("AI access after leaving: %d %v", left, err)
	}

	// Only the owner manages members.
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/workspaces/" + ws.ID + "/invites", map[string]string{"email": "x@example.com", "role": "viewer"}},
		{http.MethodPatch, "/api/workspaces/" + ws.ID + "/members/" + owner, map[string]string{"role": "viewer"}},
		{http.MethodDelete, "/api/workspaces/" + ws.ID + "/members/" + owner, nil},
		{http.MethodPatch, "/api/workspaces/" + ws.ID, map[string]string{"name": "Mine now"}},
		{http.MethodDelete, "/api/workspaces/" + ws.ID, map[string]string{"confirm": "Team"}},
		{http.MethodGet, "/api/workspaces/" + ws.ID + "/audit", nil},
	} {
		code, b := e.do(editor, c.method, c.path, c.body)
		if code != http.StatusForbidden && code != http.StatusNotFound {
			t.Errorf("editor %s %s: %d %s", c.method, c.path, code, b)
		}
	}
	// The owner can't be demoted or removed.
	if code, _ := e.do(owner, http.MethodPatch, "/api/workspaces/"+ws.ID+"/members/"+owner, map[string]string{"role": "viewer"}); code < 400 {
		t.Fatal("owner demoted")
	}
	if code, _ := e.do(owner, http.MethodDelete, "/api/workspaces/"+ws.ID+"/members/"+owner, nil); code < 400 {
		t.Fatal("owner removed")
	}

	// An invite works only for the account with that email.
	inv := e.invite(owner, ws.ID, "invitee@example.com", workspace.RoleViewer)
	thief := e.user("thief@example.com")
	if code, _ := e.do(thief, http.MethodPost, "/api/invites/"+inv.ID+"/accept", nil); code != http.StatusNotFound {
		t.Fatalf("someone else accepted: %d", code)
	}
	invitee := e.user("invitee@example.com")
	var list workspace.List
	e.must(http.StatusOK, invitee, http.MethodGet, "/api/workspaces", nil, &list)
	if len(list.Invites) != 1 || list.Invites[0].Workspace != "Team" {
		t.Fatalf("pending invites: %+v", list)
	}
	e.must(http.StatusOK, invitee, http.MethodPost, "/api/invites/"+inv.ID+"/decline", nil, nil)
	if code, _ := e.do(invitee, http.MethodPost, "/api/invites/"+inv.ID+"/accept", nil); code != http.StatusNotFound {
		t.Fatalf("accepted a declined invite: %d", code)
	}

	// Expired invites can't be accepted.
	inv = e.invite(owner, ws.ID, "invitee@example.com", workspace.RoleViewer)
	if _, err := e.pool.Exec(context.Background(), `UPDATE workspace_invites SET expires_at = now() - interval '1 minute' WHERE id = $1`, inv.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(invitee, http.MethodPost, "/api/invites/"+inv.ID+"/accept", nil); code != http.StatusNotFound {
		t.Fatalf("accepted an expired invite: %d", code)
	}

	// Members can leave on their own.
	e.must(http.StatusOK, editor, http.MethodDelete, "/api/workspaces/"+ws.ID+"/members/"+editor, nil, nil)

	// Delete needs the exact name; then nobody can reach it.
	if code, _ := e.do(owner, http.MethodDelete, "/api/workspaces/"+ws.ID, map[string]string{"confirm": "team"}); code < 400 {
		t.Fatal("deleted without the exact name")
	}
	var audit struct {
		Entries []workspace.AuditEntry `json:"entries"`
	}
	code, b := e.do(owner, http.MethodGet, "/api/workspaces/"+ws.ID+"/audit", nil)
	if code != http.StatusOK || !strings.Contains(string(b), "member.leave") || !strings.Contains(string(b), "invite.decline") {
		t.Fatalf("audit: %d %s", code, b)
	}
	_ = json.Unmarshal(b, &audit)
	e.must(http.StatusOK, owner, http.MethodDelete, "/api/workspaces/"+ws.ID, map[string]string{"confirm": "Team"}, nil)
	if code, _ := e.pull(owner, ws.ID); code != http.StatusNotFound {
		t.Fatalf("pull after delete: %d", code)
	}
	// The invite email went out.
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.mails) == 0 || e.mails[0] != "editor@example.com" {
		t.Fatalf("mails: %v", e.mails)
	}
}

func TestPlanLimits(t *testing.T) {
	e := setup(t)
	// Accounts without the team plan can't create shared workspaces.
	solo := e.user("solo@example.com")
	if code, _ := e.do(solo, http.MethodPost, "/api/workspaces", map[string]string{"name": "Mine"}); code != http.StatusForbidden {
		t.Fatalf("solo create: %d", code)
	}
	nosync := e.user("nosync@example.com")
	if code, _ := e.do(nosync, http.MethodPost, "/api/workspaces", map[string]string{"name": "Mine"}); code != http.StatusForbidden {
		t.Fatalf("no-sync create: %d", code)
	}

	owner := e.user("owner@example.com")
	ws := e.create(owner, "Team")

	// Pro Team: 10 seats, pending invites included.
	for i := 1; i <= 8; i++ {
		e.join(owner, ws.ID, fmt.Sprintf("m%d@example.com", i), workspace.RoleViewer)
	}
	last := e.invite(owner, ws.ID, "m9@example.com", workspace.RoleViewer) // seat 10
	if code, b := e.do(owner, http.MethodPost, "/api/workspaces/"+ws.ID+"/invites",
		map[string]string{"email": "m10@example.com", "role": "viewer"}); code != http.StatusConflict {
		t.Fatalf("11th seat: %d %s", code, b)
	}
	// Re-inviting someone already invited doesn't need a new seat.
	e.invite(owner, ws.ID, "m9@example.com", workspace.RoleEditor)
	m9 := e.user("m9@example.com")
	e.must(http.StatusOK, m9, http.MethodPost, "/api/invites/"+last.ID+"/accept", nil, nil)

	// Pro Individual (set by billing later) rejects invites and role changes.
	if _, err := e.pool.Exec(context.Background(), `UPDATE workspaces SET plan = 'pro_individual' WHERE id = $1`, ws.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(owner, http.MethodPost, "/api/workspaces/"+ws.ID+"/invites",
		map[string]string{"email": "late@example.com", "role": "viewer"}); code != http.StatusForbidden {
		t.Fatalf("pro_individual invite: %d", code)
	}
	if code, _ := e.do(owner, http.MethodPatch, "/api/workspaces/"+ws.ID+"/members/"+m9, map[string]string{"role": "viewer"}); code != http.StatusForbidden {
		t.Fatalf("pro_individual role change: %d", code)
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	e := setup(t)
	owner := e.user("owner@example.com")
	e.create(owner, "Team")
	ctx := context.Background()
	for _, q := range []string{
		`UPDATE audit_log SET action = 'x'`,
		`DELETE FROM audit_log`,
		`TRUNCATE audit_log`,
	} {
		if _, err := e.pool.Exec(ctx, q); err == nil {
			t.Errorf("%s: should fail", q)
		}
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&n)
	if n == 0 {
		t.Fatal("audit log lost its rows")
	}
	// Audit rows never hold note content.
	var cols int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'audit_log' AND column_name IN ('content_md', 'title')`).Scan(&cols)
	if cols != 0 {
		t.Fatal("audit_log has note content columns")
	}
}

// When the owner's plan ends, billing sets the workspace to "free": every
// member can still read and pull it, nobody can write.
func TestPlanEndedWorkspaceIsReadOnly(t *testing.T) {
	e := setup(t)
	owner := e.user("owner@example.com")
	ws := e.create(owner, "Team notes")
	editor := e.join(owner, ws.ID, "editor@example.com", workspace.RoleEditor)
	now := time.Now().UTC().Truncate(time.Millisecond)
	if code, _ := e.push(editor, ws.ID, change(noteA, "before", now, 1, 0)); code != http.StatusOK {
		t.Fatalf("push: %d", code)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE workspaces SET plan = 'free' WHERE id = $1`, ws.ID); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{owner, editor} {
		if code, _ := e.push(u, ws.ID, change(noteA, "after", now.Add(time.Second), 2, 1)); code != http.StatusForbidden {
			t.Fatalf("push on ended plan: %d", code)
		}
		if code, p := e.pull(u, ws.ID); code != http.StatusOK || len(p.Notes) != 1 || p.Notes[0].ContentMD != "before" {
			t.Fatalf("pull on ended plan: %d %+v", code, p)
		}
	}
	var list struct {
		Workspaces []workspace.Workspace `json:"workspaces"`
	}
	e.must(http.StatusOK, editor, http.MethodGet, "/api/workspaces", nil, &list)
	if len(list.Workspaces) != 1 || !list.Workspaces[0].ReadOnly {
		t.Fatalf("list: %+v", list)
	}
}

func TestPersonalReviewInList(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	me := e.user("solo@example.com")
	var l struct {
		PersonalReview workspace.PersonalReview `json:"personal_review"`
	}
	e.must(http.StatusOK, me, http.MethodGet, "/api/workspaces", nil, &l)
	if l.PersonalReview.Show || l.PersonalReview.Open != 0 {
		t.Fatalf("no propose token yet: %+v", l.PersonalReview)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO mcp_tokens (user_id, name, scope, token_hash, hint, expires_at)
		VALUES ($1, 'Agent', 'propose', 'h1', 'abcd', now() + interval '1 day')`, me); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusOK, me, http.MethodGet, "/api/workspaces", nil, &l)
	if !l.PersonalReview.Show || l.PersonalReview.Open != 0 {
		t.Fatalf("with a propose token: %+v", l.PersonalReview)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO ai_proposals (user_id, note_id, kind, base_version, author_type)
		VALUES ($1, 'n1', 'create', 0, 'ai-agent'), ($1, 'n2', 'create', 0, 'ai-agent')`, me); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1`, me); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusOK, me, http.MethodGet, "/api/workspaces", nil, &l)
	if !l.PersonalReview.Show || l.PersonalReview.Open != 2 {
		t.Fatalf("token revoked, items left: %+v", l.PersonalReview)
	}
}
