package notesync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/billing"
)

// A tiny but real GIF (http.DetectContentType checks the magic bytes); the
// last byte varies so each test image has its own hash.
func testImage(n byte, size int) ([]byte, string) {
	b := append([]byte("GIF89a"), bytes.Repeat([]byte{n}, max(size-6, 1))...)
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}

func (e *env) raw(user, method, path string, body []byte) (int, []byte, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("X-Test-User", user)
	req.Header.Set("X-CSRF-Token", "ok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func TestImages(t *testing.T) {
	e := setup(t)
	alice, bob := e.user("alice@example.com"), e.user("bob@example.com")
	small := billing.FreeQuota
	small.ImageBytes = 3000
	e.h.entitle = func(context.Context, Identity) (billing.Quota, error) { return small, nil }

	img, id := testImage(1, 1000)
	check := func(user string, ids ...string) (missing []string, room int64) {
		t.Helper()
		code, b := e.do(user, http.MethodPost, "/api/sync/images/check", map[string]any{"ids": ids})
		if code != http.StatusOK {
			t.Fatalf("check: %d %s", code, b)
		}
		var r struct {
			Missing []string
			Room    int64
		}
		mustJSON(t, b, &r)
		return r.Missing, r.Room
	}
	if m, room := check(alice, id); len(m) != 1 || room != 3000 {
		t.Fatalf("before upload: %v %d", m, room)
	}
	// The id must be the hash of the bytes, and the bytes an image.
	if code, _, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+strings.Repeat("a", 64), img); code != http.StatusBadRequest {
		t.Fatalf("wrong hash: %d", code)
	}
	text := []byte("<script>alert(1)</script>")
	sum := sha256.Sum256(text)
	if code, _, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+hex.EncodeToString(sum[:]), text); code != http.StatusUnsupportedMediaType {
		t.Fatalf("not an image: %d", code)
	}
	if code, b, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+id, img); code != http.StatusOK {
		t.Fatalf("upload: %d %s", code, b)
	}
	if code, _, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+id, img); code != http.StatusOK {
		t.Fatalf("upload again: %d", code)
	}
	if m, room := check(alice, id); len(m) != 0 || room != 2000 {
		t.Fatalf("after upload: %v %d", m, room)
	}
	code, b, hdr := e.raw(alice, http.MethodGet, "/api/sync/images/"+id, nil)
	if code != http.StatusOK || !bytes.Equal(b, img) || hdr.Get("Content-Type") != "image/gif" || hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %v", code, hdr)
	}
	// Another account can't read it.
	if code, _, _ := e.raw(bob, http.MethodGet, "/api/sync/images/"+id, nil); code != http.StatusNotFound {
		t.Fatalf("other account: %d", code)
	}
	// Over the quota: refused with limit set; status shows the usage.
	big, bigID := testImage(2, 2500)
	code, b, _ = e.raw(alice, http.MethodPut, "/api/sync/images/"+bigID, big)
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(string(b), `"limit":true`) {
		t.Fatalf("over quota: %d %s", code, b)
	}
	code, b = e.do(alice, http.MethodGet, "/api/sync/status", nil)
	if code != http.StatusOK || !strings.Contains(string(b), `"image_bytes":1000`) || !strings.Contains(string(b), `"image_bytes":3000`) {
		t.Fatalf("status: %d %s", code, b)
	}
	// An image no note refers to is removed an hour after upload, on the next
	// upload; one a note refers to stays.
	kept, keptID := testImage(3, 500)
	e.push(alice, change("note-img1", "![shot](img:"+keptID+")", e.now, 1, 0))
	if code, _, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+keptID, kept); code != http.StatusOK {
		t.Fatal("kept upload")
	}
	e.now = e.now.Add(2 * time.Hour)
	if code, b, _ := e.raw(alice, http.MethodPut, "/api/sync/images/"+bigID, big); code != http.StatusOK {
		t.Fatalf("upload after the orphan went: %d %s", code, b)
	}
	if m, _ := check(alice, id, keptID, bigID); len(m) != 1 || m[0] != id {
		t.Fatalf("orphan cleanup: %v", m)
	}
}

func TestWorkspaceImages(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, viewer, outsider := e.user("o@example.com"), e.user("v@example.com"), e.user("x@example.com")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('T', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for u, role := range map[string]string{owner: "owner", viewer: "viewer"} {
		if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, lens) VALUES ($1, $2, $3, 'marketing')`, ws, u, role); err != nil {
			t.Fatal(err)
		}
	}
	q := "?workspace=" + ws
	shown, shownID := testImage(4, 200)
	hidden, hiddenID := testImage(5, 200)
	verified := "---\nstatus: verified\n---\n# Spec\n![a](img:" + shownID + ")"
	draft := "# Draft\n![b](img:" + hiddenID + ")"
	for _, c := range []Change{change("note-wsi1", verified, e.now, 1, 0), change("note-wsi2", draft, e.now, 1, 0)} {
		code, b := e.do(owner, http.MethodPost, "/api/sync/push"+q, pushRequest{Notes: []Change{c}})
		if code != http.StatusOK || !strings.Contains(string(b), Applied) {
			t.Fatalf("push: %d %s", code, b)
		}
	}
	for id, img := range map[string][]byte{shownID: shown, hiddenID: hidden} {
		if code, b, _ := e.raw(owner, http.MethodPut, "/api/sync/images/"+id+q, img); code != http.StatusOK {
			t.Fatalf("owner upload: %d %s", code, b)
		}
	}
	// A viewer can't upload, and gets only images in notes they can see.
	if code, _, _ := e.raw(viewer, http.MethodPut, "/api/sync/images/"+shownID+q, shown); code != http.StatusForbidden {
		t.Fatalf("viewer upload: %d", code)
	}
	if code, _, _ := e.raw(viewer, http.MethodGet, "/api/sync/images/"+shownID+q, nil); code != http.StatusOK {
		t.Fatalf("viewer, verified note: %d", code)
	}
	if code, _, _ := e.raw(viewer, http.MethodGet, "/api/sync/images/"+hiddenID+q, nil); code != http.StatusNotFound {
		t.Fatalf("viewer, draft note: %d", code)
	}
	if code, _, _ := e.raw(outsider, http.MethodGet, "/api/sync/images/"+shownID+q, nil); code != http.StatusNotFound {
		t.Fatalf("outsider: %d", code)
	}
	// Personal and workspace images are apart.
	if code, _, _ := e.raw(owner, http.MethodGet, "/api/sync/images/"+shownID, nil); code != http.StatusNotFound {
		t.Fatalf("personal scope: %d", code)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM workspace_images WHERE uploaded_by = $1`, owner).Scan(&n)
	if n != 2 {
		t.Fatalf("uploaded_by: %d", n)
	}
}
