//go:build devlogin

package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"io"
	"log/slog"
)

// Run with: go test -tags devlogin ./internal/auth
func TestLocalSignIn(t *testing.T) {
	e := setup(t)
	e.svc = New(Config{PublicURL: e.srv.URL}, e.pool, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	b := e.browser(uaMac)
	if resp := b.do(http.MethodGet, "/auth/google/start", nil, nil); resp.StatusCode != http.StatusOK || !strings.Contains(readBody(resp), "Local sign-in") {
		t.Fatalf("page: %d", resp.StatusCode)
	}
	if resp := b.do(http.MethodPost, "/auth/dev", strings.NewReader("email=Dev@Example.com"), form); resp.Header.Get("Location") != "/?account=signed-in" {
		t.Fatalf("sign in: %d", resp.StatusCode)
	}
	if m := b.me(); m.User == nil || m.User.Email != "dev@example.com" {
		t.Fatalf("me: %+v", m)
	}
	// Not cross-site, not from another machine, not through a proxy.
	if resp := b.do(http.MethodPost, "/auth/dev", strings.NewReader("email=x@example.com"), map[string]string{"Origin": "https://evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site: %d", resp.StatusCode)
	}
	for _, c := range []struct{ addr, xff string }{{"192.168.1.7:5000", ""}, {"127.0.0.1:5000", "203.0.113.7"}} {
		r := httptest.NewRequest(http.MethodPost, "/auth/dev", strings.NewReader("email=x@example.com"))
		r.Header.Set("Content-Type", form["Content-Type"])
		r.Header.Set("Origin", e.srv.URL)
		r.RemoteAddr = c.addr
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		rec := httptest.NewRecorder()
		e.svc.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%+v: %d", c, rec.Code)
		}
	}
}
