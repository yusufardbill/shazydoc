package notesync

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
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/db"
)

func TestTimeJSON(t *testing.T) {
	var v Time
	if err := json.Unmarshal([]byte(`"2026-12-20T10:00:00.123456+07:00"`), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if string(b) != `"2026-12-20T03:00:00.123Z"` {
		t.Fatalf("got %s, want JavaScript's toISOString form", b)
	}
	for _, bad := range []string{`"yesterday"`, `12`, `"2026-12-20"`} {
		if err := json.Unmarshal([]byte(bad), &v); err == nil {
			t.Errorf("%s should not parse", bad)
		}
	}
}

func TestIncomingWins(t *testing.T) {
	t0 := Time{time.Unix(1000, 0)}
	t1 := Time{time.Unix(1001, 0)}
	cases := []struct {
		in, ex Note
		want   bool
	}{
		{Note{UpdatedAt: t1, Version: 1}, Note{UpdatedAt: t0, Version: 9}, true},  // newer wins
		{Note{UpdatedAt: t0, Version: 9}, Note{UpdatedAt: t1, Version: 1}, false}, // older loses
		{Note{UpdatedAt: t0, Version: 3}, Note{UpdatedAt: t0, Version: 2}, true},  // tie: higher version
		{Note{UpdatedAt: t0, Version: 2}, Note{UpdatedAt: t0, Version: 2}, false}, // full tie: keep existing
	}
	for i, c := range cases {
		if got := incomingWins(c.in, c.ex); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

func TestAllowEmails(t *testing.T) {
	ctx := context.Background()
	if q, _ := AllowEmails(nil)(ctx, Identity{Email: "a@x.io"}); q.Notes == 0 {
		t.Fatal("an empty list allows everyone")
	}
	only := AllowEmails([]string{" Me@Example.com ", ""})
	if q, _ := only(ctx, Identity{Email: "me@example.com"}); q.Notes == 0 {
		t.Fatal("listed email should be allowed")
	}
	if q, _ := only(ctx, Identity{Email: "other@example.com"}); q.Notes != 0 {
		t.Fatal("other emails should be refused")
	}
}

// ---------- integration (needs TEST_DATABASE_URL) ----------

// The tests use their own schema so they can run at the same time as the
// auth package's tests, which reset the public schema.
const testSchema = "notesync_test"

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	h    *Handler
	srv  *httptest.Server
	now  time.Time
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
	e := &env{t: t, pool: pool, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	// Fake sign-in: X-Test-User is the user id; mutations also need the
	// CSRF header, like the real auth service.
	fakeAuth := func(w http.ResponseWriter, r *http.Request, mutation bool) (Identity, bool) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			jsonError(w, http.StatusUnauthorized, "not signed in")
			return Identity{}, false
		}
		if mutation && r.Header.Get("X-CSRF-Token") != "ok" {
			jsonError(w, http.StatusForbidden, "invalid CSRF token")
			return Identity{}, false
		}
		var email string
		_ = pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email)
		return Identity{UserID: id, Email: email}, true
	}
	e.h = New(pool, fakeAuth, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.h.now = func() time.Time { return e.now }
	e.srv = httptest.NewServer(e.h)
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

func (e *env) push(user string, changes ...Change) []Result {
	e.t.Helper()
	code, b := e.do(user, http.MethodPost, "/api/sync/push", pushRequest{Notes: changes})
	if code != http.StatusOK {
		e.t.Fatalf("push: %d %s", code, b)
	}
	var r pushResponse
	if err := json.Unmarshal(b, &r); err != nil {
		e.t.Fatal(err)
	}
	return r.Results
}

func (e *env) pull(user string, cursor int64) pullResponse {
	e.t.Helper()
	code, b := e.do(user, http.MethodGet, fmt.Sprintf("/api/sync/pull?cursor=%d", cursor), nil)
	if code != http.StatusOK {
		e.t.Fatalf("pull: %d %s", code, b)
	}
	var r pullResponse
	if err := json.Unmarshal(b, &r); err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) history(user, noteID string) []HistoryEntry {
	e.t.Helper()
	code, b := e.do(user, http.MethodGet, "/api/sync/history?note="+noteID, nil)
	if code != http.StatusOK {
		e.t.Fatalf("history: %d %s", code, b)
	}
	var r struct{ History []HistoryEntry }
	if err := json.Unmarshal(b, &r); err != nil {
		e.t.Fatal(err)
	}
	return r.History
}

func change(id, content string, at time.Time, version, base int) Change {
	return Change{Note: Note{ID: id, Title: content, ContentMD: content, UpdatedAt: Time{at}, Version: version}, BaseVersion: base}
}

const noteA = "11111111-1111-4111-8111-111111111111"

func TestPushPullAndConflicts(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	t0 := e.now.Add(-time.Hour)

	// New note.
	r := e.push(alice, change(noteA, "# One", t0, 3, 0))
	if r[0].Status != Applied || r[0].Note.Version != 3 || r[0].Conflict {
		t.Fatalf("new note: %+v", r[0])
	}
	p := e.pull(alice, 0)
	if len(p.Notes) != 1 || p.Notes[0].ContentMD != "# One" || p.Cursor == 0 || p.More {
		t.Fatalf("pull: %+v", p)
	}
	if again := e.pull(alice, p.Cursor); len(again.Notes) != 0 || again.Cursor != p.Cursor {
		t.Fatalf("nothing new after the cursor: %+v", again)
	}

	// Fast-forward edit from the server version: no conflict, even with an
	// older clock.
	r = e.push(alice, change(noteA, "# Two", t0.Add(-time.Minute), 4, 3))
	if r[0].Status != Applied || r[0].Conflict || r[0].Note.Version != 4 {
		t.Fatalf("fast-forward: %+v", r[0])
	}

	// Device B edited version 3 later than device A: conflict, B wins, A's
	// version goes to history.
	r = e.push(alice, change(noteA, "# Three", t0.Add(time.Minute), 4, 3))
	if r[0].Status != Applied || !r[0].Conflict || r[0].Note.Version != 5 || r[0].Note.ContentMD != "# Three" {
		t.Fatalf("newer conflict: %+v", r[0])
	}
	h := e.history(alice, noteA)
	if len(h) != 1 || h[0].ContentMD != "# Two" || h[0].Reason != "conflict" {
		t.Fatalf("history after newer conflict: %+v", h)
	}

	// A stale edit loses: the server copy stays and the stale one is kept.
	r = e.push(alice, change(noteA, "# Stale", t0, 9, 3))
	if r[0].Status != ServerWon || !r[0].Conflict || r[0].Note.ContentMD != "# Three" {
		t.Fatalf("stale conflict: %+v", r[0])
	}
	if h := e.history(alice, noteA); len(h) != 2 || h[0].ContentMD != "# Stale" {
		t.Fatalf("stale version should be in history: %+v", h)
	}

	// Full tie keeps the existing copy.
	r = e.push(alice, change(noteA, "# Tie", t0.Add(time.Minute), 5, 1))
	if r[0].Status != ServerWon {
		t.Fatalf("tie should keep the server copy: %+v", r[0])
	}

	// Pull returns the note once, at its latest version.
	p = e.pull(alice, 0)
	if len(p.Notes) != 1 || p.Notes[0].Version != 5 {
		t.Fatalf("pull after edits: %+v", p.Notes)
	}
}

func TestTombstones(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	t0 := e.now.Add(-time.Hour)
	e.push(alice, change(noteA, "# Draft", t0, 1, 0))
	e.push(alice, change(noteA, "# Stale", t0.Add(-time.Minute), 2, 0)) // loses, kept in history
	cursor := e.pull(alice, 0).Cursor

	del := change(noteA, "# Draft", t0.Add(time.Minute), 2, 1)
	del.DeletedAt = &Time{t0.Add(time.Minute)}
	del.IsPinned = true
	r := e.push(alice, del)
	if r[0].Status != Applied || r[0].Note.DeletedAt == nil || r[0].Note.ContentMD != "" || r[0].Note.IsPinned {
		t.Fatalf("tombstone: %+v", r[0])
	}
	p := e.pull(alice, cursor)
	if len(p.Notes) != 1 || p.Notes[0].DeletedAt == nil {
		t.Fatalf("other devices should pull the delete: %+v", p.Notes)
	}
	if h := e.history(alice, noteA); len(h) != 0 {
		t.Fatalf("deleting forever clears history: %+v", h)
	}
	if code, b := e.do(alice, http.MethodGet, "/api/sync/status", nil); code != 200 || !strings.Contains(string(b), `"notes":0`) {
		t.Fatalf("tombstones don't count toward usage: %d %s", code, b)
	}

	// Deleted forever always wins: an offline copy pushed later, even with a
	// newer timestamp and a higher version, never brings the note back.
	cursor = p.Cursor
	for _, stale := range []Change{
		change(noteA, "# Offline edit", t0.Add(time.Hour), 9, 1),
		change(noteA, "# Offline edit", t0.Add(time.Hour), 9, 3),
	} {
		r = e.push(alice, stale)
		if r[0].Status != ServerWon || r[0].Note == nil || r[0].Note.DeletedAt == nil || r[0].Note.ContentMD != "" {
			t.Fatalf("stale copy after delete forever: %+v", r[0])
		}
	}
	if p := e.pull(alice, cursor); len(p.Notes) != 0 {
		t.Fatalf("a stale push changes nothing others pull: %+v", p.Notes)
	}
	if h := e.history(alice, noteA); len(h) != 0 {
		t.Fatalf("a stale push keeps no text after delete forever: %+v", h)
	}
}

func TestUsersAreIsolated(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	bob := e.user("bob@example.com")
	t0 := e.now.Add(-time.Hour)
	e.push(alice, change(noteA, "# Alice secret", t0, 1, 0))
	e.push(alice, change(noteA, "# Alice older", t0.Add(-time.Minute), 1, 0)) // history entry

	if p := e.pull(bob, 0); len(p.Notes) != 0 {
		t.Fatalf("bob must not see alice's notes: %+v", p.Notes)
	}
	if h := e.history(bob, noteA); len(h) != 0 {
		t.Fatalf("bob must not see alice's history: %+v", h)
	}
	// The same client id in another account is a separate note.
	r := e.push(bob, change(noteA, "# Bob", t0.Add(-2*time.Hour), 1, 0))
	if r[0].Status != Applied || r[0].Conflict || r[0].Note.ContentMD != "# Bob" {
		t.Fatalf("bob's note: %+v", r[0])
	}
	if p := e.pull(alice, 0); len(p.Notes) != 1 || p.Notes[0].ContentMD != "# Alice secret" {
		t.Fatalf("alice's note must be untouched: %+v", p.Notes)
	}
}

func TestValidationAndQuotas(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	t0 := e.now.Add(-time.Hour)

	big := change("22222222-2222-4222-8222-222222222222", strings.Repeat("x", MaxNoteBytes+1), t0, 1, 0)
	nul := change("33333333-3333-4333-8333-333333333333", "a\x00b", t0, 1, 0)
	badID := change("../etc", "x", t0, 1, 0)
	future := change(noteA, "# Future", e.now.Add(48*time.Hour), 1, 0)
	r := e.push(alice, big, nul, badID, future)
	for i := 0; i < 3; i++ {
		if r[i].Status != Rejected || r[i].Error == "" {
			t.Errorf("change %d should be rejected: %+v", i, r[i])
		}
	}
	if r[3].Status != Applied || !r[3].Note.UpdatedAt.Equal(e.now) {
		t.Fatalf("a future updated_at is clamped to the server time: %+v", r[3])
	}

	e.h.store.maxBytes = 10
	e.h.store.maxNotes = 2
	r = e.push(alice,
		change("44444444-4444-4444-8444-444444444444", "12345678901", t0, 1, 0), // over 10 bytes in total
		change("55555555-5555-4555-8555-555555555555", "ok", t0, 1, 0),
		change("66666666-6666-4666-8666-666666666666", "no", t0, 1, 0), // third live note
	)
	if r[0].Status != Rejected || r[1].Status != Applied || r[2].Status != Rejected {
		t.Fatalf("quotas: %+v", r)
	}
	// Shrinking still works when over quota.
	r = e.push(alice, change(noteA, "#", e.now, 2, 1))
	if r[0].Status != Applied {
		t.Fatalf("shrinking a note must always work: %+v", r[0])
	}

	// Bad requests.
	if code, _ := e.do(alice, http.MethodPost, "/api/sync/push", pushRequest{}); code != http.StatusBadRequest {
		t.Fatalf("empty push: %d", code)
	}
	dup := change(noteA, "x", t0, 1, 0)
	if code, _ := e.do(alice, http.MethodPost, "/api/sync/push", pushRequest{Notes: []Change{dup, dup}}); code != http.StatusBadRequest {
		t.Fatalf("duplicate ids: %d", code)
	}
	if code, _ := e.do(alice, http.MethodGet, "/api/sync/pull?cursor=-1", nil); code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d", code)
	}
}

func TestPullPages(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	e.h.store.pageSize = 2
	var changes []Change
	for i := 0; i < 5; i++ {
		changes = append(changes, change(fmt.Sprintf("%08d-0000-4000-8000-000000000000", i), "n", e.now, 1, 0))
	}
	e.push(alice, changes...)
	seen := map[string]bool{}
	cursor := int64(0)
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("too many pages")
		}
		p := e.pull(alice, cursor)
		for _, n := range p.Notes {
			seen[n.ID] = true
		}
		cursor = p.Cursor
		if !p.More {
			break
		}
	}
	if len(seen) != 5 {
		t.Fatalf("paging lost notes: %d", len(seen))
	}
}

func TestAccessChecks(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	if code, _ := e.do("", http.MethodGet, "/api/sync/pull", nil); code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", code)
	}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/sync/push", strings.NewReader(`{"notes":[]}`))
	req.Header.Set("X-Test-User", alice)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("push without CSRF token: %d", resp.StatusCode)
	}

	e.h.entitle = AllowEmails([]string{"someone-else@example.com"})
	if code, b := e.do(alice, http.MethodGet, "/api/sync/status", nil); code != 200 || !strings.Contains(string(b), `"enabled":false`) {
		t.Fatalf("status without entitlement: %d %s", code, b)
	}
	// Graceful downgrade: reading stays allowed, pushing doesn't.
	if code, _ := e.do(alice, http.MethodGet, "/api/sync/pull", nil); code != http.StatusOK {
		t.Fatalf("pull without entitlement: %d", code)
	}
	if code, _ := e.do(alice, http.MethodPost, "/api/sync/push", pushRequest{Notes: []Change{change("note-0001", "x", e.now, 1, 0)}}); code != http.StatusForbidden {
		t.Fatalf("push without entitlement: %d", code)
	}
	e.h.entitle = AllowEmails(nil)
	e.h.pullRL.Allow(alice)

	e.h.pullRL.Allow(alice) // status above counted one
	for i := 0; i < 200; i++ {
		code, _ := e.do(alice, http.MethodGet, "/api/sync/pull", nil)
		if code == http.StatusTooManyRequests {
			return
		}
	}
	t.Fatal("pull should be rate limited")
}

// When a plan ends, synced notes stay readable: status says read_only and
// pull still returns them, but pushes are refused until the plan is back.
func TestPlanEndedReadOnly(t *testing.T) {
	e := setup(t)
	bob := e.user("bob@example.com")
	if r := e.push(bob, change("note-bob1", "# Kept", e.now, 1, 0)); r[0].Status != Applied {
		t.Fatalf("push: %+v", r)
	}
	e.h.entitle = AllowEmails([]string{"someone-else@example.com"})
	code, b := e.do(bob, http.MethodGet, "/api/sync/status", nil)
	if code != 200 || !strings.Contains(string(b), `"read_only":true`) || !strings.Contains(string(b), `"enabled":false`) {
		t.Fatalf("status: %d %s", code, b)
	}
	if p := e.pull(bob, 0); len(p.Notes) != 1 || p.Notes[0].ContentMD != "# Kept" {
		t.Fatalf("pull after plan ended: %+v", p)
	}
	if code, _ := e.do(bob, http.MethodPost, "/api/sync/push", pushRequest{Notes: []Change{change("note-bob1", "# Edit", e.now, 2, 1)}}); code != http.StatusForbidden {
		t.Fatalf("push after plan ended: %d", code)
	}
	// An account that never synced isn't read-only, just off.
	carol := e.user("carol@example.com")
	if _, b := e.do(carol, http.MethodGet, "/api/sync/status", nil); !strings.Contains(string(b), `"read_only":false`) {
		t.Fatalf("status for an account without notes: %s", b)
	}
}

// TestPlanQuota: an account's plan quota (Free: 50 notes, 1 MB) limits what
// it can add, while its synced notes stay readable, editable and deletable.
func TestPlanQuota(t *testing.T) {
	e := setup(t)
	alice := e.user("alice@example.com")
	e.h.entitle = func(context.Context, Identity) (billing.Quota, error) {
		return billing.Quota{Notes: 2, Bytes: 2 << 10}, nil
	}
	t0 := e.now.Add(-time.Hour)
	const b1, b2, b3 = "a1111111-1111-4111-8111-111111111111", "a2222222-2222-4222-8222-222222222222", "a3333333-3333-4333-8333-333333333333"
	r := e.push(alice, change(b1, "one", t0, 1, 0), change(b2, "two", t0, 1, 0), change(b3, "three", t0, 1, 0))
	if r[0].Status != Applied || r[1].Status != Applied || r[2].Status != Rejected || !r[2].Limit || !strings.Contains(r[2].Error, "up to 2 notes") {
		t.Fatalf("note quota: %+v", r)
	}
	big := change(b1, strings.Repeat("x", 3<<10), t0, 2, 1)
	big.Title = "big"
	r = e.push(alice, big)
	if r[0].Status != Rejected || !strings.Contains(r[0].Error, "2 KB of cloud storage") {
		t.Fatalf("byte quota: %+v", r)
	}
	code, b := e.do(alice, http.MethodGet, "/api/sync/status", nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"notes":2,"push_notes"`) || !strings.Contains(string(b), `"total_bytes":2048`) {
		t.Fatalf("status: %d %s", code, b)
	}

	// The plan shrinks below what's synced: nothing is lost.
	e.h.entitle = func(context.Context, Identity) (billing.Quota, error) {
		return billing.Quota{Notes: 1, Bytes: 1}, nil
	}
	if got := e.pull(alice, 0); len(got.Notes) != 2 {
		t.Fatalf("pull over quota: %+v", got)
	}
	r = e.push(alice, change(b1, "on", t0.Add(time.Minute), 2, 1)) // shrinks
	if r[0].Status != Applied {
		t.Fatalf("edit that shrinks: %+v", r)
	}
	gone := change(b2, "", t0.Add(time.Minute), 2, 1)
	gone.DeletedAt = &Time{t0.Add(time.Minute)}
	if r = e.push(alice, gone); r[0].Status != Applied {
		t.Fatalf("delete over quota: %+v", r)
	}
	if r = e.push(alice, change(b3, "new", t0, 1, 0)); r[0].Status != Rejected {
		t.Fatalf("adding over quota: %+v", r)
	}
}
