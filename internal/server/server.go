// Package server serves the embedded frontend with security headers.
package server

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"html"
	"io/fs"
	"mime"
	"net/http"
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
// /api/, /auth/, /p/ (public share links), /mcp, /mcp/* and /feed go to the api handler.
type Handler struct {
	assets    map[string]asset
	api       http.Handler
	contact   string // the contact line's HTML
	publicURL string
}

// legalPages are served at clean URLs (/privacy, /terms).
var legalPages = map[string]string{"/privacy": "/privacy.html", "/terms": "/terms.html"}

// Placeholders filled in when the server starts: contactPlaceholder (on the
// Privacy and Terms pages) by SetContact, publicURLPlaceholder (in the link
// preview tags) by SetPublicURL.
var (
	contactPlaceholder   = []byte("<!--contact-->")
	publicURLPlaceholder = []byte("__PUBLIC_URL__")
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

// fill rebuilds every asset that has a placeholder from its embedded bytes.
func (h *Handler) fill() {
	for p, a := range h.assets {
		if !bytes.Contains(a.raw, contactPlaceholder) && !bytes.Contains(a.raw, publicURLPlaceholder) {
			continue
		}
		b := bytes.ReplaceAll(a.raw, contactPlaceholder, []byte(h.contact))
		b = bytes.ReplaceAll(b, publicURLPlaceholder, []byte(html.EscapeString(h.publicURL)))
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
		r.URL.Path == "/feed" || strings.HasPrefix(r.URL.Path, "/feed/")) {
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
	w.Header().Set("Content-Security-Policy", cspWithNonce(nonce))
	w.Header().Set("Content-Type", a.ctype)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}
