package publish

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestCheckHookURL(t *testing.T) {
	for in, want := range map[string]string{
		"": "", " https://dokploy.example.com/api/deploy/abc ": "https://dokploy.example.com/api/deploy/abc",
		"https://api.vercel.com:443/v1/hook?x=1#frag": "https://api.vercel.com:443/v1/hook?x=1",
		"https://8.8.8.8/hook":                        "https://8.8.8.8/hook",
	} {
		if got, err := checkHookURL(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"http://example.com/x", "https://example.com:8080/x", "https://u:p@example.com/x", "https:///x", "file:///etc/passwd",
		"https://127.0.0.1/x", "https://10.0.0.1/", "https://169.254.169.254/latest", "https://[::1]/", "https://[::ffff:10.0.0.1]/", "example.com",
		"https://example.com/" + strings.Repeat("a", 500)} {
		if got, err := checkHookURL(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for in, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "::ffff:8.8.8.8": true,
		"0.0.0.0": false, "127.0.0.1": false, "10.1.2.3": false, "172.17.0.1": false, "192.168.1.1": false, "100.64.0.1": false,
		"169.254.169.254": false, "224.0.0.1": false, "255.255.255.255": false, "::": false, "::1": false, "fe80::1": false, "fd00::1": false,
		"::ffff:127.0.0.1": false, "::127.0.0.1": false, "64:ff9b::7f00:1": false, "2002:7f00:1::": false, "2001:0:1::": false,
	} {
		if got := publicAddr(netip.MustParseAddr(in)); got != want {
			t.Errorf("%s: got %v", in, got)
		}
	}
}

// The check is on the dialed address, so a public name that points at a
// private address is refused as well.
func TestHookNeverDialsPrivate(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	h := &Handler{cfg: Config{HookClient: hookClient(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	for _, u := range []string{srv.URL, "https://localhost/x"} {
		if err := h.callHook(context.Background(), u, "main"); !errors.Is(err, errHookURL) {
			t.Errorf("%s: %v", u, err)
		}
	}
	if hit {
		t.Error("the private server was reached")
	}
	if err := dialPublic("tcp4", "8.8.8.8:80", nil); err == nil {
		t.Error("port 80 was allowed")
	}
	if err := dialPublic("tcp4", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public address: %v", err)
	}
}
