package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const verifiedDoc = "---\nstatus: verified\nai_safe: true\nroles: [backend]\nlast_verified: 2026-12-10\n---\n# Checkout API\nPOST /checkout\n"

func fakeServer(t *testing.T, docs *[]map[string]any, got *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shz_mcp_test" {
			http.Error(w, `{"error":"bad token"}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/ai/docs":
			_ = json.NewEncoder(w).Encode(map[string]any{"scope": "developer", "lens": "backend", "docs": *docs})
		case "/api/ai/proposals":
			_ = json.NewDecoder(r.Body).Decode(got)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"p1","findings":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func run(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	c, err := newCLI(srv.URL, "shz_mcp_test", &out, &errb)
	if err != nil {
		t.Fatal(err)
	}
	code := map[string]func([]string) int{"pull": c.pull, "propose": c.propose, "pack": c.pack}[args[0]](args[1:])
	return code, out.String(), errb.String()
}

func TestCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	now := time.Now().UTC()
	docs := []map[string]any{{"id": "01ABCDEFGHJK", "title": "Checkout API", "version": 3, "updated_at": now, "content_md": verifiedDoc}}
	got := map[string]any{}
	srv := fakeServer(t, &docs, &got)
	defer srv.Close()

	if code, _, errs := run(t, srv, "pull", "--role", "marketing"); code == 0 || !strings.Contains(errs, "bound to the backend lens") {
		t.Fatalf("role check: %d %s", code, errs)
	}
	if code, _, errs := run(t, srv, "pull", "--dir", "../outside"); code == 0 || !strings.Contains(errs, "outside the current folder") {
		t.Fatalf("dir outside: %d %s", code, errs)
	}
	code, out, errs := run(t, srv, "pull", "--role", "backend")
	if code != 0 || !strings.Contains(out, "1 written") {
		t.Fatalf("pull: %d %s %s", code, out, errs)
	}
	file := filepath.Join("shazydoc-docs", "checkout-api-01abcdef.md")
	if b, err := os.ReadFile(file); err != nil || string(b) != verifiedDoc {
		t.Fatalf("pulled file: %v %q", err, b)
	}

	// A local edit survives the next pull, even when the server moved on.
	edited := strings.Replace(verifiedDoc, "POST /checkout", "POST /v2/checkout", 1)
	if err := os.WriteFile(file, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	docs[0]["version"] = 4
	if code, _, errs := run(t, srv, "pull"); code != 0 || !strings.Contains(errs, "local changes") {
		t.Fatalf("keep local edit: %d %s", code, errs)
	}
	if b, _ := os.ReadFile(file); string(b) != edited {
		t.Fatal("local edit was overwritten")
	}

	// propose sends the edit against the version that was pulled (3).
	if code, out, errs := run(t, srv, "propose", file, "--message", "v2 path"); code != 0 || !strings.Contains(out, "version 3") {
		t.Fatalf("propose: %d %s %s", code, out, errs)
	}
	if got["note_id"] != "01ABCDEFGHJK" || got["base_version"] != float64(3) || got["content_md"] != edited || got["kind"] != "update" {
		t.Fatalf("proposal body: %v", got)
	}
	if code, _, errs := run(t, srv, "propose", file); code == 0 || !strings.Contains(errs, "--message") {
		t.Fatalf("message required: %d %s", code, errs)
	}

	// Path guards: ../ and a symlink out of the folder are refused.
	secret := filepath.Join(t.TempDir(), "secret.md")
	_ = os.WriteFile(secret, []byte("x"), 0o644)
	if code, _, errs := run(t, srv, "propose", "shazydoc-docs/../../"+filepath.Base(secret), "--message", "x"); code == 0 || !strings.Contains(errs, "not inside") {
		t.Fatalf("traversal: %d %s", code, errs)
	}
	if err := os.Symlink(secret, filepath.Join("shazydoc-docs", "link.md")); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := run(t, srv, "propose", "shazydoc-docs/link.md", "--message", "x"); code == 0 {
		t.Fatalf("symlink escape was read: %s", errs)
	}

	// pack: holds on a secret until --reviewed, and drafts stay out.
	docs = append(docs, map[string]any{"id": "01DRAFTDRAFT", "title": "Draft", "version": 1, "updated_at": now, "content_md": "# Draft notes\n"})
	code, out, _ = run(t, srv, "pack")
	if code != 0 || !strings.Contains(out, "# Checkout API") || strings.Contains(out, "Draft notes") {
		t.Fatalf("pack: %d %s", code, out)
	}
	docs[0]["content_md"] = verifiedDoc + "key " + "AKIA" + "IOSFODNN7EXAMPLE\n"
	if code, _, errs := run(t, srv, "pack", "--out", "pack.md"); code == 0 || !strings.Contains(errs, "looks like a secret") {
		t.Fatalf("pack scanner: %d %s", code, errs)
	}
	if code, _, errs := run(t, srv, "pack", "--out", "pack.md", "--reviewed"); code != 0 {
		t.Fatalf("pack reviewed: %s", errs)
	}
	if _, err := os.Stat("pack.md"); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := run(t, srv, "pack", "--out", "../pack.md", "--reviewed"); code == 0 || !strings.Contains(errs, "outside") {
		t.Fatalf("pack out outside: %d %s", code, errs)
	}
}

func TestNewCLIRefusesPlainHTTP(t *testing.T) {
	if _, err := newCLI("http://note.example.com", "t", nil, nil); err == nil {
		t.Fatal("plain http to a remote host was allowed")
	}
	if _, err := newCLI("https://note.example.com/x", "t", nil, nil); err == nil {
		t.Fatal("a path was allowed")
	}
}
