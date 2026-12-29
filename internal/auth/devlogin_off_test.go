//go:build !devlogin

package auth

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A normal build has no local sign-in, even where it would be allowed. This
// needs no database, so the Docker image build runs it too.
func TestNormalBuildHasNoLocalSignIn(t *testing.T) {
	svc := New(Config{PublicURL: "http://localhost:8080"}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if svc.CanSignIn() {
		t.Fatal("sign-in is on without Google")
	}
	for _, r := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/auth/google/start", nil),
		httptest.NewRequest(http.MethodPost, "/auth/dev", strings.NewReader("email=a@example.com")),
	} {
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", r.Method, r.URL.Path, rec.Code)
		}
	}
}
