package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newTest(t *testing.T) *Handler {
	t.Helper()
	h, err := New(fstest.MapFS{
		"index.html":         {Data: []byte(`<!doctype html><meta name="csp-nonce" content="__CSP_NONCE__"><title>x</title>`)},
		"styles/app.css":     {Data: []byte("body{}")},
		"mermaid-frame.html": {Data: []byte("<!doctype html><title>d</title>")},
		"dist/app.js":        {Data: []byte("console.log(1)")},
		"dist/.gitkeep":      {Data: nil},
		"embed.go":           {Data: []byte("package web")},
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-API", "1")
	}))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func get(h http.Handler, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIndexAndHeaders(t *testing.T) {
	rec := get(newTest(t), "GET", "/", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>x</title>") {
		t.Fatalf("index: %d %q", rec.Code, rec.Body.String())
	}
	h := rec.Header()
	if !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal("missing CSP")
	}
	if strings.Contains(h.Get("Content-Security-Policy"), "unsafe") {
		t.Fatal("CSP must not allow unsafe-*")
	}
	for _, k := range []string{"X-Content-Type-Options", "Strict-Transport-Security", "Referrer-Policy", "X-Frame-Options"} {
		if h.Get(k) == "" {
			t.Fatalf("missing %s", k)
		}
	}
	if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Fatalf("content-type %q", h.Get("Content-Type"))
	}
}

func TestETag(t *testing.T) {
	h := newTest(t)
	rec := get(h, "GET", "/dist/app.js", nil)
	etag := rec.Header().Get("ETag")
	if rec.Code != 200 || etag == "" {
		t.Fatalf("first: %d etag=%q", rec.Code, etag)
	}
	rec = get(h, "GET", "/dist/app.js", map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("want 304, got %d", rec.Code)
	}
}

func TestGzip(t *testing.T) {
	h, err := New(fstest.MapFS{"dist/app.js": {Data: []byte(strings.Repeat("console.log('shazydoc');\n", 200))}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := get(h, "GET", "/dist/app.js", map[string]string{"Accept-Encoding": "gzip, br"})
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Body.Len() >= 200*24 {
		t.Fatalf("not gzipped: %q len=%d", rec.Header().Get("Content-Encoding"), rec.Body.Len())
	}
	rec = get(h, "GET", "/dist/app.js", nil)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("gzip without Accept-Encoding")
	}
}

func TestNotFoundAndHidden(t *testing.T) {
	h := newTest(t)
	for _, p := range []string{"/nope", "/embed.go", "/dist/.gitkeep", "/../etc/passwd"} {
		if rec := get(h, "GET", p, nil); rec.Code != 404 {
			t.Fatalf("%s: want 404, got %d", p, rec.Code)
		}
	}
}

func TestHealthAndMethods(t *testing.T) {
	h := newTest(t)
	if rec := get(h, "GET", "/healthz", nil); rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("healthz: %d", rec.Code)
	}
	if rec := get(h, "POST", "/", nil); rec.Code != 405 {
		t.Fatalf("POST: want 405, got %d", rec.Code)
	}
}

func TestIndexNonce(t *testing.T) {
	h := newTest(t)
	a := get(h, "GET", "/", nil)
	b := get(h, "GET", "/index.html", nil)
	if strings.Contains(a.Body.String(), "__CSP_NONCE__") {
		t.Fatal("placeholder not replaced")
	}
	csp := a.Header().Get("Content-Security-Policy")
	i := strings.Index(csp, "'nonce-")
	if i < 0 {
		t.Fatalf("no nonce in CSP: %s", csp)
	}
	nonce := csp[i+7 : i+7+strings.Index(csp[i+7:], "'")]
	if !strings.Contains(a.Body.String(), `content="`+nonce+`"`) {
		t.Fatal("body nonce does not match CSP")
	}
	if a.Header().Get("Content-Security-Policy") == b.Header().Get("Content-Security-Policy") {
		t.Fatal("nonce must change per response")
	}
	if a.Header().Get("Cache-Control") != "no-store" || a.Header().Get("ETag") != "" {
		t.Fatal("index must not be cached")
	}
}

func TestDiagramFrameCSP(t *testing.T) {
	h := newTest(t)
	rec := get(h, "GET", "/mermaid-frame.html", nil)
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'self'") || !strings.Contains(csp, "script-src 'self';") {
		t.Fatalf("frame CSP: %s", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatal("frame must be frameable by the app only")
	}
	// The relaxed style policy must not leak to other pages.
	for _, p := range []string{"/", "/dist/app.js"} {
		if strings.Contains(get(h, "GET", p, nil).Header().Get("Content-Security-Policy"), "unsafe-inline") {
			t.Fatalf("%s allows unsafe-inline", p)
		}
	}
}

func TestAPIRoutesGoToAPIHandler(t *testing.T) {
	h := newTest(t)
	for _, p := range []string{"/api/config", "/auth/google/start", "/oauth/token", "/.well-known/oauth-authorization-server", "/.well-known/oauth-protected-resource/mcp"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, nil))
		if rec.Header().Get("X-Test-API") != "1" {
			t.Errorf("%s: not routed to the API handler", p)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing security headers", p)
		}
	}
}

// /privacy and /terms are public pages at clean URLs, with the contact line
// filled in by SetContact (escaped), and they work without the API.
func TestLegalPages(t *testing.T) {
	page := []byte("<!doctype html><title>p</title><p>Contact: <!--contact--></p>")
	h, err := New(fstest.MapFS{
		"index.html":   {Data: []byte("<title>x</title>")},
		"privacy.html": {Data: page},
		"terms.html":   {Data: page},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/privacy", "/terms"} {
		rec := get(h, "GET", p, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "haven't been published yet") {
			t.Fatalf("%s without contact: %d %q", p, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("%s: missing CSP", p)
		}
	}
	h.SetContact("mailto:hello@example.com?subject=a&b=<x>")
	body := get(h, "GET", "/privacy", nil).Body.String()
	if !strings.Contains(body, `<a href="mailto:hello@example.com?subject=a&amp;b=&lt;x&gt;" rel="noopener noreferrer">hello@example.com</a>`) {
		t.Fatalf("contact link: %q", body)
	}
	h.SetContact("https://example.com/help")
	body = get(h, "GET", "/terms", nil).Body.String()
	if !strings.Contains(body, `>example.com/help</a>`) || strings.Contains(body, "hello@example.com") {
		t.Fatalf("second SetContact: %q", body)
	}
	if rec := get(h, "GET", "/privacy/x", nil); rec.Code != 404 {
		t.Fatalf("/privacy/x: %d", rec.Code)
	}
}

// Link preview tags get absolute URLs from PUBLIC_URL; local mode leaves
// them relative, and the placeholder never reaches a page.
func TestPublicURLInPreviewTags(t *testing.T) {
	page := []byte(`<meta property="og:url" content="__PUBLIC_URL__/"><meta property="og:image" content="__PUBLIC_URL__/og.png"><meta name="csp-nonce" content="__CSP_NONCE__">`)
	h, err := New(fstest.MapFS{"index.html": {Data: page}, "terms.html": {Data: []byte(`<meta content="__PUBLIC_URL__/terms"><!--contact-->`)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if body := get(h, "GET", "/", nil).Body.String(); !strings.Contains(body, `content="/og.png"`) || strings.Contains(body, "__PUBLIC_URL__") {
		t.Fatalf("local mode: %s", body)
	}
	h.SetPublicURL("https://shazydoc.cloud/")
	body := get(h, "GET", "/", nil).Body.String()
	if !strings.Contains(body, `content="https://shazydoc.cloud/og.png"`) || strings.Contains(body, "__CSP_NONCE__") {
		t.Fatalf("index: %s", body)
	}
	h.SetContact("mailto:hi@example.com")
	body = get(h, "GET", "/terms", nil).Body.String()
	if !strings.Contains(body, `content="https://shazydoc.cloud/terms"`) || !strings.Contains(body, "hi@example.com") {
		t.Fatalf("terms: %s", body)
	}
	h.SetPublicURL(`https://x.example/"><script>`)
	if body := get(h, "GET", "/", nil).Body.String(); strings.Contains(body, "<script>") {
		t.Fatalf("not escaped: %s", body)
	}
}

func TestAnalytics(t *testing.T) {
	newH := func() *Handler {
		h, err := New(fstest.MapFS{
			"index.html":   {Data: []byte(`<head><meta name="csp-nonce" content="__CSP_NONCE__"><!--analytics--></head>`)},
			"privacy.html": {Data: []byte(`<head><!--analytics--></head><ul><!--analytics-policy--></ul>`)},
			"terms.html":   {Data: []byte(`<head><!--analytics--></head>`)},
			"share.html":   {Data: []byte(`<head></head>`)},
		}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	tag := `<script defer src="https://stats.example.com/script.js"></script>`

	// Off: no script, CSP unchanged, Privacy says no analytics.
	h := newH()
	for _, p := range []string{"/", "/privacy", "/terms"} {
		rec := get(h, "GET", p, nil)
		if strings.Contains(rec.Body.String(), "script.js") || strings.Contains(rec.Body.String(), "<!--analytics") {
			t.Fatalf("off %s: %s", p, rec.Body.String())
		}
		if strings.Contains(rec.Header().Get("Content-Security-Policy"), "stats.example.com") {
			t.Fatalf("off %s CSP: %s", p, rec.Header().Get("Content-Security-Policy"))
		}
	}
	if !strings.Contains(get(h, "GET", "/privacy", nil).Body.String(), "We don't use analytics") {
		t.Fatal("privacy line when off")
	}

	// On.
	h.SetAnalytics("https://stats.example.com")
	for _, p := range []string{"/", "/privacy", "/terms", "/privacy.html"} {
		rec := get(h, "GET", p, nil)
		if !strings.Contains(rec.Body.String(), tag) {
			t.Fatalf("on %s: %s", p, rec.Body.String())
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self' https://stats.example.com;") ||
			!strings.Contains(csp, "connect-src 'self' https://stats.example.com;") {
			t.Fatalf("on %s CSP: %s", p, csp)
		}
	}
	if !strings.Contains(get(h, "GET", "/privacy", nil).Body.String(), "Medama") {
		t.Fatal("privacy line when on")
	}
	// Signed in: the start page is the app, so no script.
	rec := get(h, "GET", "/", map[string]string{"Cookie": sessionCookie + "=x"})
	if strings.Contains(rec.Body.String(), "script.js") || strings.Contains(rec.Header().Get("Content-Security-Policy"), "stats.example.com") {
		t.Fatalf("signed in: %s / %s", rec.Body.String(), rec.Header().Get("Content-Security-Policy"))
	}
	// Other pages never get it.
	if rec := get(h, "GET", "/share.html", nil); strings.Contains(rec.Header().Get("Content-Security-Policy"), "stats.example.com") {
		t.Fatal("share.html CSP")
	}
	// Off again.
	h.SetAnalytics("")
	if strings.Contains(get(h, "GET", "/terms", nil).Body.String(), "script.js") {
		t.Fatal("turned off")
	}
}

func TestAnalyticsURL(t *testing.T) {
	ok := map[string]string{
		"":                           "",
		"https://stats.example.com/": "https://stats.example.com",
		"https://example.com/medama": "https://example.com/medama",
		"http://localhost:8081":      "http://localhost:8081",
	}
	for in, want := range ok {
		got, err := AnalyticsURL(in)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"http://stats.example.com", "stats.example.com", "https://x.com/?a=1", "https://x.com/#a", "https://u:p@x.com", `https://x.com/"a`, "javascript:alert(1)"} {
		if _, err := AnalyticsURL(in); err == nil {
			t.Fatalf("%q accepted", in)
		}
	}
}
