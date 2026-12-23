// Package server serves the embedded frontend with security headers.
package server

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"html"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// CSP: everything is self-hosted (fonts included), so no third-party origins.
// CodeMirror injects its styles with a <style> tag, so index.html gets a
// per-response nonce for style-src instead of 'unsafe-inline'.
const cspRest = "img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; " +
	"manifest-src 'self'; worker-src 'self'"

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; " + cspRest

func cspWithNonce(nonce string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'nonce-" + nonce + "'; " + cspRest
}

// withOrigin adds origin to a CSP's script-src and connect-src, for pages
// that load the analytics script. Empty origin leaves the CSP as it is.
func withOrigin(policy, origin string) string {
	if origin == "" {
		return policy
	}
	policy = strings.Replace(policy, "script-src 'self'", "script-src 'self' "+origin, 1)
	return strings.Replace(policy, "connect-src 'self'", "connect-src 'self' "+origin, 1)
}

// cspDiagramFrame is for /mermaid-frame.html only: a hidden same-origin
// iframe where mermaid draws. Mermaid sets inline style attributes while it
// measures text, so this page (and no other) allows inline styles. Scripts
// stay 'self', and only the app itself may frame it.
const cspDiagramFrame = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// noncePlaceholder in index.html is replaced with the response's nonce.
var noncePlaceholder = []byte("__CSP_NONCE__")

func newNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return base64.StdEncoding.EncodeToString(b)
}

type asset struct {
	body  []byte
	gz    []byte // nil when compression doesn't help
	etag  string
	ctype string
	raw   []byte // the file as embedded, before placeholders are filled
}

func compress(b []byte, ctype string) []byte {
	if len(b) < 1024 || !(strings.HasPrefix(ctype, "text/") || strings.Contains(ctype, "javascript") || strings.Contains(ctype, "svg") || strings.Contains(ctype, "json")) {
		return nil
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(b)
	_ = zw.Close()
	if buf.Len() >= len(b) {
		return nil
	}
	return buf.Bytes()
}

// Handler serves files from root with ETags, plus /healthz. Requests under
// /api/, /auth/, /p/ (public share links), /mcp, /mcp/*, /feed, /oauth/ and
// /.well-known/oauth-* (OAuth for MCP) go to the api handler.
type Handler struct {
	assets    map[string]asset
	api       http.Handler
	contact   string // the contact line's HTML
	publicURL string
	// Analytics (MEDAMA_URL): the script tag and the origin it loads from.
	// Both empty when analytics are off.
	analyticsTag    string
	analyticsOrigin string
}

// legalPages are served at clean URLs (/privacy, /terms).
var legalPages = map[string]string{"/privacy": "/privacy.html", "/terms": "/terms.html"}

// Placeholders filled in when the server starts: contactPlaceholder (on the
// Privacy and Terms pages) by SetContact, publicURLPlaceholder (in the link
// preview tags) by SetPublicURL.
var (
	contactPlaceholder   = []byte("<!--contact-->")
	publicURLPlaceholder = []byte("__PUBLIC_URL__")
	// analyticsPlaceholder sits in the <head> of the start page and the
	// legal pages; analyticsPolicyPlaceholder is the Privacy page's line
	// about analytics. Both are filled by SetAnalytics.
	analyticsPlaceholder       = []byte("<!--analytics-->")
	analyticsPolicyPlaceholder = []byte("<!--analytics-policy-->")
)

// sessionCookie is the auth package's sign-in cookie. The start page is
// also the app, so it loads the analytics script only for visitors who
// aren't signed in.
const sessionCookie = "__Host-sd_session"

const (
	policyNoAnalytics = `<li>We don't use analytics or tracking scripts, and the app loads nothing from other sites.</li>`
	policyAnalytics   = `<li>We don't use tracking cookies or ad trackers. To count visits, the start page (until you sign in), this page and the Terms load Medama, a cookieless analytics script, from a server we run. It sends the page address, the site you came from, your browser's time zone and how long the page was open, and it stores nothing on your device. It doesn't load once you're signed in, and never on share links.</li>`
)

// SetContact fills the contact line of the Privacy and Terms pages with a
// link to contact (an https:// or mailto: address, already checked by the
// caller). Empty says that no contact is published yet.
func (h *Handler) SetContact(contact string) {
	line := "contact details for this service haven't been published yet."
	if contact != "" {
		text := strings.TrimPrefix(strings.TrimPrefix(contact, "mailto:"), "https://")
		if i := strings.IndexByte(text, '?'); i >= 0 {
			text = text[:i]
		}
		line = `<a href="` + html.EscapeString(contact) + `" rel="noopener noreferrer">` + html.EscapeString(text) + `</a>`
	}
	h.contact = line
	h.fill()
}

// SetPublicURL sets the origin used in link preview tags (og:url, og:image),
// which need absolute URLs. Empty (local mode) leaves them relative.
func (h *Handler) SetPublicURL(u string) {
	h.publicURL = strings.TrimSuffix(u, "/")
	h.fill()
}

// SetAnalytics turns on Medama analytics with the base URL of a Medama
// server (already checked by AnalyticsURL), or turns it off with "". The
// script goes on the start page for signed-out visitors and on /privacy and
// /terms, never on share links (/p/, whose URLs carry tokens) or the
// sign-in pages, which the auth package renders.
func (h *Handler) SetAnalytics(base string) {
	h.analyticsTag, h.analyticsOrigin = "", ""
	if base != "" {
		u, err := url.Parse(base)
		if err != nil {
			return
		}
		h.analyticsOrigin = u.Scheme + "://" + u.Host
		h.analyticsTag = `<script defer src="` + html.EscapeString(strings.TrimSuffix(base, "/")+"/script.js") + `"></script>`
	}
	h.fill()
}

// AnalyticsURL checks MEDAMA_URL: an https:// address with no query or
// fragment (http:// only for localhost). Empty is fine and means off.
func AnalyticsURL(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(s, `"'<> `) {
		return "", errors.New("MEDAMA_URL must be an https:// address with no query")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", errors.New("MEDAMA_URL must be an https:// address with no query")
	}
	return strings.TrimSuffix(s, "/"), nil
}

// fill rebuilds every asset that has a placeholder from its embedded bytes.
// The start page keeps its analytics placeholder: serveIndex fills it per
// request.
func (h *Handler) fill() {
	policy := policyNoAnalytics
	if h.analyticsTag != "" {
		policy = policyAnalytics
	}
	for p, a := range h.assets {
		if !bytes.Contains(a.raw, contactPlaceholder) && !bytes.Contains(a.raw, publicURLPlaceholder) &&
			!bytes.Contains(a.raw, analyticsPlaceholder) && !bytes.Contains(a.raw, analyticsPolicyPlaceholder) {
			continue
		}
		b := bytes.ReplaceAll(a.raw, contactPlaceholder, []byte(h.contact))
		b = bytes.ReplaceAll(b, publicURLPlaceholder, []byte(html.EscapeString(h.publicURL)))
		b = bytes.ReplaceAll(b, analyticsPolicyPlaceholder, []byte(policy))
		if p != "/index.html" {
			b = bytes.ReplaceAll(b, analyticsPlaceholder, []byte(h.analyticsTag))
		}
		h.assets[p] = newAsset(b, a.ctype, a.raw)
	}
}

func newAsset(b []byte, ct string, raw []byte) asset {
	sum := sha256.Sum256(b)
	return asset{body: b, gz: compress(b, ct), etag: `"` + hex.EncodeToString(sum[:8]) + `"`, ctype: ct, raw: raw}
}

// New loads every file in root into memory and hashes it for ETags.
func New(root fs.FS, api http.Handler) (*Handler, error) {
	h := &Handler{assets: map[string]asset{}, api: api}
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".go") || path.Base(p) == ".gitkeep" {
			return err
		}
		b, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		ct := mime.TypeByExtension(path.Ext(p))
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.assets["/"+p] = newAsset(b, ct, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	h.SetContact("")
	return h, nil
}

func setSecurityHeaders(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("Content-Security-Policy", csp)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Cross-Origin-Opener-Policy", "same-origin")
	hd.Set("Cross-Origin-Resource-Policy", "same-origin")
	hd.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok"))
		return
	}
	if h.api != nil && (strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") ||
		strings.HasPrefix(r.URL.Path, "/p/") || r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") ||
		r.URL.Path == "/feed" || strings.HasPrefix(r.URL.Path, "/feed/") ||
		strings.HasPrefix(r.URL.Path, "/oauth/") || strings.HasPrefix(r.URL.Path, "/.well-known/oauth-")) {
		h.api.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	} else if file, ok := legalPages[p]; ok {
		p = file
	}
	a, ok := h.assets[p]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if p == "/index.html" {
		h.serveIndex(w, r, a)
		return
	}
	if (p == "/privacy.html" || p == "/terms.html") && h.analyticsOrigin != "" {
		w.Header().Set("Content-Security-Policy", withOrigin(csp, h.analyticsOrigin))
	}
	if p == "/mermaid-frame.html" {
		w.Header().Set("Content-Security-Policy", cspDiagramFrame)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	}
	w.Header().Set("Content-Type", a.ctype)
	w.Header().Set("ETag", a.etag)
	body := a.body
	if a.gz != nil {
		w.Header().Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			body = a.gz
		}
	}
	// Assets are not fingerprinted, so revalidate every time (cheap 304s).
	w.Header().Set("Cache-Control", "no-cache")
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, a.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// serveIndex renders the shell with a fresh CSP nonce. It is small, so it is
// sent uncompressed and never cached.
func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request, a asset) {
	nonce := newNonce()
	body := bytes.ReplaceAll(a.body, noncePlaceholder, []byte(nonce))
	tag, origin := h.analyticsTag, h.analyticsOrigin
	if _, err := r.Cookie(sessionCookie); err == nil {
		tag, origin = "", "" // signed in: this is the app, not the landing page
	}
	body = bytes.ReplaceAll(body, analyticsPlaceholder, []byte(tag))
	w.Header().Set("Content-Security-Policy", withOrigin(cspWithNonce(nonce), origin))
	w.Header().Set("Content-Type", a.ctype)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}
