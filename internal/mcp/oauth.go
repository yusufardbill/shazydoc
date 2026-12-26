package mcp

// OAuth 2.1 for the personal MCP endpoint, following the MCP authorization
// spec: Shazydoc is its own authorization server. An MCP client (claude.ai,
// Claude Code, ...) finds it through the protected resource metadata, signs
// the user in with their normal Shazydoc session, asks on a consent page for
// read-only or read & write, and gets a short-lived access token plus a
// refresh token. A public client's refresh token rotates on every use; a
// client with a secret keeps its refresh token (Gemini asks for this), since
// stealing it alone isn't enough.
//
// A grant is an mcp_tokens row of scope read or write: it counts toward the
// plan's personal token limit, shows in AI access with Revoke, and its
// access token works on /mcp like a pasted token. Workspace endpoints keep
// pasted tokens only.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/notesync"
)

const (
	accessTTL     = time.Hour
	grantTTL      = 90 * 24 * time.Hour // renewed by every refresh
	codeTTL       = 5 * time.Minute
	metadataTTL   = 24 * time.Hour
	refreshPrefix = "shz_mcr_"
	clientPrefix  = "shzc_"
	// The Gemini app registers 6 (3 Google hosts x 2 paths).
	maxRedirectURIs = 10
	maxClientName   = 100
	// The Gemini app sends a state of about 1,100 characters. The whole
	// authorize query must stay under 3,000 so it fits the sign-in cookie.
	maxState = 2048

	scopeRead  = "notes:read"
	scopeWrite = "notes:write"
	// scopePropose: writes become suggestions in the user's AI review queue.
	scopePropose = "notes:propose"
)

// oauthOn reports whether this server signs MCP clients in itself.
func (h *Handler) oauthOn() bool { return h.cfg.Browser != nil && h.cfg.PublicURL != "" }

func (h *Handler) resourceURL() string { return h.cfg.PublicURL + "/mcp" }

func (h *Handler) resourceMetadataURL() string {
	return h.cfg.PublicURL + "/.well-known/oauth-protected-resource/mcp"
}

func (h *Handler) routeOAuth() {
	if !h.oauthOn() {
		return
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		h.mux.HandleFunc("GET "+p, h.cors(h.handleResourceMetadata))
		h.mux.HandleFunc("OPTIONS "+p, h.cors(nil))
	}
	h.mux.HandleFunc("GET /.well-known/oauth-authorization-server", h.cors(h.handleServerMetadata))
	h.mux.HandleFunc("OPTIONS /.well-known/oauth-authorization-server", h.cors(nil))
	h.mux.HandleFunc("GET /oauth/authorize", h.handleAuthorize)
	h.mux.HandleFunc("POST /oauth/authorize", h.handleConsent)
	h.mux.HandleFunc("POST /oauth/token", h.cors(h.handleToken))
	h.mux.HandleFunc("OPTIONS /oauth/token", h.cors(nil))
	h.mux.HandleFunc("POST /oauth/register", h.cors(h.handleRegister))
	h.mux.HandleFunc("OPTIONS /oauth/register", h.cors(nil))
}

// cors lets browser-based MCP clients read the metadata and call the token
// and registration endpoints. None of them use cookies.
func (h *Handler) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
		hd.Set("Access-Control-Max-Age", "600")
		hd.Set("Cross-Origin-Resource-Policy", "cross-origin")
		if next == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

// ---------- metadata ----------

func (h *Handler) handleResourceMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSONCached(w, map[string]any{
		"resource":                 h.resourceURL(),
		"authorization_servers":    []string{h.cfg.PublicURL},
		"scopes_supported":         []string{scopeRead, scopePropose, scopeWrite},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Shazydoc",
		"resource_documentation":   h.cfg.PublicURL + "/#guide-mcp",
	})
}

func (h *Handler) handleServerMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSONCached(w, map[string]any{
		"issuer":                                         h.cfg.PublicURL,
		"authorization_endpoint":                         h.cfg.PublicURL + "/oauth/authorize",
		"token_endpoint":                                 h.cfg.PublicURL + "/oauth/token",
		"registration_endpoint":                          h.cfg.PublicURL + "/oauth/register",
		"scopes_supported":                               []string{scopeRead, scopePropose, scopeWrite},
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// writeJSONCached is writeJSON without its no-store header.
func writeJSONCached(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// challengeHeader is the WWW-Authenticate value on a 401 from /mcp.
func (h *Handler) challengeHeader(tokenSent bool) string {
	if !h.oauthOn() {
		return `Bearer realm="shazydoc"`
	}
	v := fmt.Sprintf(`Bearer resource_metadata="%s", scope="%s"`, h.resourceMetadataURL(), scopeRead)
	if tokenSent {
		v += `, error="invalid_token"`
	}
	return v
}

// ---------- clients ----------

type oauthClient struct {
	ID           string
	Kind         string // registered or metadata
	Name         string
	RedirectURIs []string
	SecretHash   []byte
}

var errUnknownClient = errors.New("unknown client")

// validRedirect accepts https URLs and http loopback URLs, without a
// fragment or user info.
func validRedirect(raw string) bool {
	if len(raw) > 2000 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil || u.Host == "" || u.Opaque != "" ||
		!plainHost(u.Host) {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		host := u.Hostname()
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

// plainHost allows host[:port] made of letters, digits, dots, hyphens and
// an IPv6 literal's brackets and colons, so the origin is safe to put in a
// CSP header.
func plainHost(h string) bool {
	for _, c := range h {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == ':' || c == '[' || c == ']') {
			return false
		}
	}
	return h != ""
}

// logURIs keeps a log line short: at most 10 URIs of at most 200 bytes.
func logURIs(us []string) []string {
	out := make([]string, 0, min(len(us), 10))
	for i, u := range us {
		if i == 10 {
			break
		}
		if len(u) > 200 {
			u = u[:200] + "…"
		}
		out = append(out, u)
	}
	return out
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if !utf8.ValidString(s) {
		return ""
	}
	if utf8.RuneCountInString(s) > maxClientName {
		s = string([]rune(s)[:maxClientName])
	}
	return s
}

// metadataClientID reports whether client_id is a client metadata document
// URL: https with a path.
func metadataClientID(id string) bool {
	u, err := url.Parse(id)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Path != "" && u.Path != "/" &&
		u.Fragment == "" && u.User == nil && len(id) <= 512
}

// client returns a registered client, or a metadata-document client,
// fetching (or refreshing) its document as needed.
func (h *Handler) client(ctx context.Context, id string) (oauthClient, error) {
	var c oauthClient
	var fetched time.Time
	err := h.db.QueryRow(ctx, `SELECT id, kind, client_name, redirect_uris, secret_hash, fetched_at FROM oauth_clients WHERE id = $1`, id).
		Scan(&c.ID, &c.Kind, &c.Name, &c.RedirectURIs, &c.SecretHash, &fetched)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	if !metadataClientID(id) {
		if !found {
			return c, errUnknownClient
		}
		return c, nil
	}
	if found && h.now().Sub(fetched) < metadataTTL {
		return c, nil
	}
	fresh, err := h.fetchClient(ctx, id)
	if err != nil {
		if found {
			return c, nil // keep using the cached document for now
		}
		h.cfg.Log.Warn("oauth client metadata", "client_id", id, "err", err)
		return c, errUnknownClient
	}
	_, err = h.db.Exec(ctx, `INSERT INTO oauth_clients (id, kind, client_name, redirect_uris, fetched_at)
		VALUES ($1, 'metadata', $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET client_name = $2, redirect_uris = $3, fetched_at = $4`,
		id, fresh.Name, fresh.RedirectURIs, h.now())
	return fresh, err
}

// fetchClient reads a client metadata document and checks it.
func (h *Handler) fetchClient(ctx context.Context, id string) (oauthClient, error) {
	c := oauthClient{ID: id, Kind: "metadata"}
	body, err := h.fetchMetadata(ctx, id)
	if err != nil {
		return c, err
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return c, fmt.Errorf("metadata document: %w", err)
	}
	if doc.ClientID != id {
		return c, errors.New("metadata document: client_id doesn't match its URL")
	}
	if doc.AuthMethod != "" && doc.AuthMethod != "none" {
		return c, fmt.Errorf("metadata document: token_endpoint_auth_method %q isn't supported", doc.AuthMethod)
	}
	c.Name = cleanName(doc.ClientName)
	if c.Name == "" {
		return c, errors.New("metadata document: no client_name")
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > maxRedirectURIs {
		return c, errors.New("metadata document: redirect_uris")
	}
	for _, u := range doc.RedirectURIs {
		if !validRedirect(u) {
			return c, fmt.Errorf("metadata document: redirect URI %q isn't https or localhost", u)
		}
	}
	c.RedirectURIs = doc.RedirectURIs
	return c, nil
}

// publicAddr refuses connections to private, loopback and other
// non-public addresses, after DNS resolution (so a name can't point inside).
func publicAddr(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	a := ap.Addr().Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() ||
		netip.MustParsePrefix("100.64.0.0/10").Contains(a) || netip.MustParsePrefix("fc00::/7").Contains(a) {
		return fmt.Errorf("address %s isn't public", a)
	}
	return nil
}

var metadataClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		Proxy:                  nil,
		DialContext:            (&net.Dialer{Timeout: 3 * time.Second, Control: publicAddr}).DialContext,
		TLSHandshakeTimeout:    3 * time.Second,
		ResponseHeaderTimeout:  3 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects aren't followed") },
}

func fetchMetadataHTTP(ctx context.Context, id string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := metadataClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metadata document: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 64<<10 {
		return nil, errors.New("metadata document is over 64 KB")
	}
	return body, nil
}

// handleRegister is dynamic client registration (RFC 7591).
func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !h.registerRL.Allow(h.cfg.ClientIP(r)) {
		w.Header().Set("Retry-After", "3600")
		oauthError(w, http.StatusTooManyRequests, "invalid_client_metadata", "Too many registrations from this address. Try again later.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var in struct {
		RedirectURIs  []string `json:"redirect_uris"`
		ClientName    string   `json:"client_name"`
		AuthMethod    *string  `json:"token_endpoint_auth_method"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	// A refused registration is logged with what the client asked for (no
	// secrets are in a registration), so a client that can't connect shows why.
	refuse := func(code, desc string) {
		h.cfg.Log.Warn("oauth registration refused", "reason", desc, "client_name", cleanName(in.ClientName),
			"redirect_uris", logURIs(in.RedirectURIs), "grant_types", in.GrantTypes, "response_types", in.ResponseTypes)
		oauthError(w, http.StatusBadRequest, code, desc)
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		refuse("invalid_client_metadata", "The body must be a JSON client registration.")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > maxRedirectURIs {
		refuse("invalid_redirect_uri", fmt.Sprintf("Give 1 to %d redirect_uris.", maxRedirectURIs))
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			refuse("invalid_redirect_uri", "Redirect URIs must be https, or http on localhost, without a fragment.")
			return
		}
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			refuse("invalid_client_metadata", "Only the authorization_code and refresh_token grants are supported.")
			return
		}
	}
	for _, t := range in.ResponseTypes {
		if t != "code" {
			refuse("invalid_client_metadata", "Only the code response type is supported.")
			return
		}
	}
	// RFC 7591's default is client_secret_basic.
	method := "client_secret_basic"
	if in.AuthMethod != nil {
		method = *in.AuthMethod
	}
	if method != "none" && method != "client_secret_post" && method != "client_secret_basic" {
		refuse("invalid_client_metadata", "token_endpoint_auth_method must be none, client_secret_post or client_secret_basic.")
		return
	}
	name := cleanName(in.ClientName)
	if name == "" {
		u, _ := url.Parse(in.RedirectURIs[0])
		name = u.Hostname()
	}
	id := clientPrefix + randomString(16)
	var secret string
	var secretHash []byte
	if method != "none" {
		secret = randomString(32)
		secretHash = hashToken(secret)
	}
	now := h.now()
	if _, err := h.db.Exec(r.Context(), `INSERT INTO oauth_clients (id, kind, client_name, redirect_uris, secret_hash, created_at, fetched_at)
		VALUES ($1, 'registered', $2, $3, $4, $5, $5)`, id, name, in.RedirectURIs, secretHash, now); err != nil {
		h.fail(w, "register oauth client", err)
		return
	}
	out := map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                name,
		"redirect_uris":              in.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": method,
	}
	if secret != "" {
		out["client_secret"] = secret
		out["client_secret_expires_at"] = 0
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, out)
}

func randomString(n int) string {
	tok, _ := newToken()
	if n > 43 {
		n = 43
	}
	return tok[len(tokenPrefix) : len(tokenPrefix)+n]
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// ---------- authorize ----------

// authRequest is a checked authorization request.
type authRequest struct {
	Client      oauthClient
	RedirectURI string
	State       string
	Challenge   string
	WantWrite   bool
	WantPropose bool
}

// redirectError is an error that goes back to the client's redirect URI.
type redirectError struct{ code, desc string }

// parseAuthRequest checks the request. The first error (bad client or
// redirect URI) is shown as a page, never redirected, so the endpoint
// can't send anyone to an address the client didn't register.
func (h *Handler) parseAuthRequest(ctx context.Context, q url.Values) (authRequest, string, *redirectError, error) {
	var a authRequest
	cid := q.Get("client_id")
	if cid == "" || len(cid) > 512 {
		return a, "This link is missing the app's client ID.", nil, nil
	}
	c, err := h.client(ctx, cid)
	if errors.Is(err, errUnknownClient) {
		return a, "Shazydoc doesn't know this app, or couldn't read its details. Start connecting again from the app.", nil, nil
	}
	if err != nil {
		return a, "", nil, err
	}
	a.Client = c
	a.RedirectURI = q.Get("redirect_uri")
	if a.RedirectURI == "" && len(c.RedirectURIs) == 1 {
		a.RedirectURI = c.RedirectURIs[0]
	}
	ok := false
	for _, u := range c.RedirectURIs {
		if u == a.RedirectURI {
			ok = true
		}
	}
	if !ok {
		return a, "This app asked to send you back to an address it didn't register, so Shazydoc stopped here.", nil, nil
	}
	a.State = q.Get("state")
	if len(a.State) > maxState {
		return a, "", &redirectError{"invalid_request", "state is too long"}, nil
	}
	if q.Get("response_type") != "code" {
		return a, "", &redirectError{"unsupported_response_type", "Only response_type=code is supported."}, nil
	}
	a.Challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || len(a.Challenge) != 43 {
		return a, "", &redirectError{"invalid_request", "PKCE with code_challenge_method=S256 is required."}, nil
	}
	if _, err := base64.RawURLEncoding.DecodeString(a.Challenge); err != nil {
		return a, "", &redirectError{"invalid_request", "code_challenge isn't base64url."}, nil
	}
	if res := q.Get("resource"); res != "" && !h.ourResource(res) {
		return a, "", &redirectError{"invalid_target", "This server only issues tokens for " + h.resourceURL() + "."}, nil
	}
	for _, s := range strings.Fields(q.Get("scope")) {
		switch s {
		case scopeWrite:
			a.WantWrite = true
		case scopePropose:
			a.WantPropose = true
		}
	}
	return a, "", nil, nil
}

func (h *Handler) ourResource(res string) bool {
	return strings.TrimRight(res, "/") == h.resourceURL()
}

// sendBack redirects to the client with params, plus iss (RFC 9207).
func (h *Handler) sendBack(w http.ResponseWriter, r *http.Request, a authRequest, params url.Values) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, backURL(h.cfg.PublicURL, a, params), http.StatusSeeOther)
}

// answerBack is sendBack for the consent form's answer: a page that moves on
// to the app by itself. A 303 there would be checked against the page's
// form-action at every hop, and some apps' callbacks redirect again to
// another origin (the Gemini app's does), which the browser then blocks.
func (h *Handler) answerBack(w http.ResponseWriter, a authRequest, params url.Values) {
	h.oauthPage(w, http.StatusOK, oauthPage{Title: "Returning to the app", Text: "If nothing happens, select Continue.",
		Continue: backURL(h.cfg.PublicURL, a, params)})
}

func backURL(iss string, a authRequest, params url.Values) string {
	u, _ := url.Parse(a.RedirectURI)
	q := u.Query()
	for k, v := range params {
		q[k] = v
	}
	if a.State != "" {
		q.Set("state", a.State)
	}
	q.Set("iss", iss)
	u.RawQuery = q.Encode()
	return u.String()
}

func (h *Handler) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	if !h.ipRL.Allow(h.cfg.ClientIP(r)) {
		h.oauthPage(w, http.StatusTooManyRequests, oauthPage{Title: "Too many requests", Text: "Wait a minute and try again."})
		return
	}
	if len(r.URL.RawQuery) > 3000-len("/oauth/authorize?") {
		h.cfg.Log.Warn("oauth authorize refused", "reason", "query too long", "query_len", len(r.URL.RawQuery))
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Can't connect this app", Text: "The request from the app is too long."})
		return
	}
	a, problem, rerr, err := h.parseAuthRequest(r.Context(), r.URL.Query())
	if err != nil {
		h.cfg.Log.Error("oauth authorize", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	if problem != "" {
		h.cfg.Log.Warn("oauth authorize refused", "reason", problem, "client_name", a.Client.Name, "redirect_uri", cut(a.RedirectURI, 200))
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Can't connect this app", Text: problem})
		return
	}
	if rerr != nil {
		h.cfg.Log.Warn("oauth authorize refused", "reason", rerr.desc, "client_name", a.Client.Name, "state_len", len(r.URL.Query().Get("state")))
		h.sendBack(w, r, a, url.Values{"error": {rerr.code}, "error_description": {rerr.desc}})
		return
	}
	b, ok, err := h.cfg.Browser(r)
	if err != nil {
		h.cfg.Log.Error("oauth session", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	if !ok {
		if h.cfg.RememberNext != nil {
			h.cfg.RememberNext(w, "/oauth/authorize?"+r.URL.RawQuery)
		}
		h.oauthPage(w, http.StatusOK, oauthPage{
			Title:   "Sign in to connect " + a.Client.Name,
			Text:    "Sign in to Shazydoc first. You'll come back here to choose what " + a.Client.Name + " can do.",
			SignIn:  true,
			Google:  h.cfg.GoogleSignIn,
			EmailNo: "If you sign in with an email link, open the link in this browser.",
		})
		return
	}
	h.consentPage(w, r, a, b)
}

func (h *Handler) consentPage(w http.ResponseWriter, r *http.Request, a authRequest, b identity.Browser) {
	if b.Pending {
		h.oauthPage(w, http.StatusOK, oauthPage{Title: "You're at the device limit",
			Text: "This browser is signed in but waits for a device slot. Open Shazydoc, remove a device under Account, then start connecting again."})
		return
	}
	p := oauthPage{
		Title:      "Connect " + a.Client.Name + " to Shazydoc",
		Text:       a.Client.Name + " wants to use your Shazydoc notes as " + b.Email + ". Your trash stays out of reach.",
		Consent:    true,
		Access:     a.access(),
		CSRF:       b.CSRF,
		Params:     consentParams(a),
		ReturnHost: returnHost(a.RedirectURI),
		Localhost:  isLoopback(a.RedirectURI),
		Unverified: a.Client.Kind == "registered",
	}
	if a.Client.Kind == "metadata" {
		p.ClientURL = a.Client.ID
	}
	q, err := h.cfg.Quota(r.Context(), b.Identity)
	if err != nil {
		h.cfg.Log.Error("oauth quota", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	switch {
	case q.Notes == 0:
		p.Blocked = "AI access (MCP) needs a plan with cloud sync."
	case q.MCPTokens > 0:
		n, err := h.activePersonal(r.Context(), b.UserID)
		if err != nil {
			h.cfg.Log.Error("oauth token count", "err", err)
			h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
			return
		}
		if n >= q.MCPTokens {
			p.Blocked = planTokenError(q.MCPTokens).Error() + " You'll find it in Shazydoc under Account, AI access."
		}
	}
	spaces, err := h.spaces(r.Context(), b.UserID, "")
	if err != nil {
		h.cfg.Log.Error("oauth workspaces", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	for _, s := range spaces {
		if !s.Paused {
			p.Spaces = append(p.Spaces, consentSpace{ID: s.ID, Name: s.Name, MayPropose: s.Role != notesync.RoleViewer})
		}
	}
	h.oauthPage(w, http.StatusOK, p)
}

func (h *Handler) activePersonal(ctx context.Context, userID string) (int, error) {
	var n int
	err := h.db.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2
		AND workspace_id IS NULL`, userID, h.now()).Scan(&n)
	return n, err
}

// consentFields are the authorization request's parameters, carried through
// the consent form and checked again on submit.
var consentFields = []string{"client_id", "redirect_uri", "response_type", "state", "code_challenge", "code_challenge_method", "resource", "scope"}

type hiddenField struct{ Name, Value string }

func consentParams(a authRequest) []hiddenField {
	vals := map[string]string{
		"client_id": a.Client.ID, "redirect_uri": a.RedirectURI, "response_type": "code", "state": a.State,
		"code_challenge": a.Challenge, "code_challenge_method": "S256",
	}
	if a.WantWrite || a.WantPropose {
		vals["scope"] = oauthScope(a.access())
	}
	var out []hiddenField
	for _, k := range consentFields {
		if v := vals[k]; v != "" {
			out = append(out, hiddenField{k, v})
		}
	}
	return out
}

func returnHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func isLoopback(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http"
}

// sameSite accepts a form post from this origin only.
func (h *Handler) sameSite(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		return o == h.cfg.PublicURL
	}
	s := r.Header.Get("Sec-Fetch-Site")
	return s == "" || s == "same-origin"
}

// handleConsent is the consent form's submit: allow (with an access level)
// or cancel.
func (h *Handler) handleConsent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Can't connect this app", Text: "The form didn't come through. Start connecting again from the app."})
		return
	}
	if !h.sameSite(r) {
		h.oauthPage(w, http.StatusForbidden, oauthPage{Title: "Can't connect this app", Text: "This form has to be sent from Shazydoc."})
		return
	}
	a, problem, rerr, err := h.parseAuthRequest(r.Context(), r.PostForm)
	if err != nil {
		h.cfg.Log.Error("oauth consent", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	if problem != "" {
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Can't connect this app", Text: problem})
		return
	}
	if rerr != nil {
		h.answerBack(w, a, url.Values{"error": {rerr.code}, "error_description": {rerr.desc}})
		return
	}
	b, ok, err := h.cfg.Browser(r)
	if err != nil {
		h.cfg.Log.Error("oauth session", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	if !ok || b.Pending || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(b.CSRF)) != 1 {
		h.oauthPage(w, http.StatusForbidden, oauthPage{Title: "Can't connect this app", Text: "Your session changed. Start connecting again from the app."})
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		h.answerBack(w, a, url.Values{"error": {"access_denied"}, "error_description": {"The user cancelled."}})
		return
	}
	scope := "read"
	switch r.PostForm.Get("access") {
	case "read":
	case "write", "propose":
		scope = r.PostForm.Get("access")
	default:
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Pick the access", Text: "Choose read only, propose only or read & write. Start connecting again from the app."})
		return
	}
	spaces := map[string]string{}
	for k, v := range r.PostForm {
		if id, ok := strings.CutPrefix(k, spaceField); ok && v[0] != accessOff {
			spaces[id] = v[0]
		}
	}
	if !validSpaces(spaces) {
		h.oauthPage(w, http.StatusBadRequest, oauthPage{Title: "Pick the access", Text: "Choose off, read only or propose only for each workspace. Start connecting again from the app."})
		return
	}
	code, hash := newCode()
	now := h.now()
	if _, err := h.db.Exec(r.Context(), `INSERT INTO oauth_codes (code_hash, client_id, user_id, redirect_uri, code_challenge, scope, created_at, expires_at, workspaces)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, hash, a.Client.ID, b.UserID, a.RedirectURI, a.Challenge, scope, now, now.Add(codeTTL), spaces); err != nil {
		h.cfg.Log.Error("oauth code", "err", err)
		h.oauthPage(w, http.StatusInternalServerError, oauthPage{Title: "Something went wrong", Text: "Try again in a moment."})
		return
	}
	h.answerBack(w, a, url.Values{"code": {code}})
}

func newCode() (string, []byte) {
	tok, _ := newToken()
	code := "shz_mca_" + tok[len(tokenPrefix):]
	return code, hashToken(code)
}

// ---------- token ----------

// tokenClient authenticates the client at the token endpoint: a public
// client by client_id, a registered confidential one by its secret (form
// or Basic).
func (h *Handler) tokenClient(r *http.Request) (oauthClient, bool, error) {
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id == "" || len(id) > 512 {
		return oauthClient{}, false, nil
	}
	c, err := h.client(r.Context(), id)
	if errors.Is(err, errUnknownClient) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if c.SecretHash != nil {
		if subtle.ConstantTimeCompare(hashToken(secret), c.SecretHash) != 1 {
			return c, false, nil
		}
	} else if secret != "" {
		return c, false, nil
	}
	return c, true, nil
}

func (h *Handler) handleToken(w http.ResponseWriter, r *http.Request) {
	if !h.tokenRL.Allow(h.cfg.ClientIP(r)) {
		w.Header().Set("Retry-After", "60")
		oauthError(w, http.StatusTooManyRequests, "invalid_request", "Too many requests. Try again in a minute.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "Send the request as application/x-www-form-urlencoded.")
		return
	}
	c, ok, err := h.tokenClient(r)
	if err != nil {
		h.fail(w, "oauth client", err)
		return
	}
	if !ok {
		h.cfg.Log.Warn("oauth token refused", "reason", "unknown client or wrong credentials", "grant_type", r.PostForm.Get("grant_type"))
		w.Header().Set("WWW-Authenticate", `Basic realm="shazydoc"`)
		oauthError(w, http.StatusUnauthorized, "invalid_client", "Unknown client or wrong client credentials.")
		return
	}
	if res := r.PostForm.Get("resource"); res != "" && !h.ourResource(res) {
		h.cfg.Log.Warn("oauth token refused", "reason", "other resource", "client_name", c.Name, "resource", cut(res, 200))
		oauthError(w, http.StatusBadRequest, "invalid_target", "This server only issues tokens for "+h.resourceURL()+".")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		h.exchangeCode(w, r, c)
	case "refresh_token":
		h.refresh(w, r, c)
	default:
		h.cfg.Log.Warn("oauth token refused", "reason", "unsupported grant_type", "client_name", c.Name, "grant_type", cut(r.PostForm.Get("grant_type"), 200))
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
	}
}

// grantError is a token endpoint error that the client gets as invalid_grant.
type grantError string

func (e grantError) Error() string { return string(e) }

func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~') {
			return false
		}
	}
	return true
}

func (h *Handler) exchangeCode(w http.ResponseWriter, r *http.Request, c oauthClient) {
	code := r.PostForm.Get("code")
	verifier := r.PostForm.Get("code_verifier")
	if code == "" || len(code) > 100 || !validVerifier(verifier) {
		h.cfg.Log.Warn("oauth token refused", "reason", "missing code or bad code_verifier", "client_name", c.Name, "verifier_len", len(verifier))
		oauthError(w, http.StatusBadRequest, "invalid_request", "code and a PKCE code_verifier are required.")
		return
	}
	now := h.now()
	var access, refresh, scope string
	var replay grantError // set when the revoke below must commit
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var userID, clientID, redirectURI, challenge string
		var expires time.Time
		var used *time.Time
		var tokenID *string
		var spaces map[string]string
		err := tx.QueryRow(r.Context(), `SELECT user_id::text, client_id, redirect_uri, code_challenge, scope, expires_at, used_at, token_id::text, workspaces
			FROM oauth_codes WHERE code_hash = $1 FOR UPDATE`, hashToken(code)).
			Scan(&userID, &clientID, &redirectURI, &challenge, &scope, &expires, &used, &tokenID, &spaces)
		if errors.Is(err, pgx.ErrNoRows) {
			return grantError("The authorization code is invalid.")
		}
		if err != nil {
			return err
		}
		if used != nil {
			// A replayed code: revoke what the first use got.
			if tokenID != nil {
				if _, err := tx.Exec(r.Context(), `UPDATE mcp_tokens SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, *tokenID, now); err != nil {
					return err
				}
				if err := audit.Log(r.Context(), tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenRevoke,
					Detail: map[string]any{"token_id": *tokenID, "reason": "oauth_code_reuse"}}); err != nil {
					return err
				}
			}
			replay = grantError("The authorization code was already used.")
			return nil
		}
		if !now.Before(expires) || clientID != c.ID {
			return grantError("The authorization code is invalid or expired.")
		}
		if ru := r.PostForm.Get("redirect_uri"); ru != "" && ru != redirectURI {
			return grantError("redirect_uri doesn't match the authorization request.")
		}
		sum := sha256.Sum256([]byte(verifier))
		if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) != 1 {
			return grantError("The PKCE code_verifier doesn't match.")
		}
		var email string
		if err := tx.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil {
			return err
		}
		q, err := h.cfg.Quota(r.Context(), identity.Identity{UserID: userID, Email: email})
		if err != nil {
			return err
		}
		if q.Notes == 0 {
			return grantError("This account's plan doesn't include AI access (MCP).")
		}
		if err := lockUser(r.Context(), tx, userID); err != nil {
			return err
		}
		if err := roomForToken(r.Context(), tx, userID, q.MCPTokens, now); err != nil {
			var pl planLimitError
			if errors.As(err, &pl) || errors.Is(err, errTooManyTokens) {
				return grantError(err.Error())
			}
			return err
		}
		name := c.Name
		if utf8.RuneCountInString(name) > maxTokenName {
			name = string([]rune(name)[:maxTokenName])
		}
		var accessHash, refreshHash []byte
		access, accessHash = newToken()
		refresh, refreshHash = newRefresh()
		var id string
		if err := tx.QueryRow(r.Context(), `INSERT INTO mcp_tokens (user_id, name, token_hash, hint, created_at, expires_at, scope,
			oauth_client_id, access_expires_at, refresh_hash) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id::text`,
			userID, name, accessHash, access[len(access)-4:], now, now.Add(grantTTL), scope, c.ID, now.Add(accessTTL), refreshHash).
			Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE oauth_codes SET used_at = $2, token_id = $3 WHERE code_hash = $1`, hashToken(code), now, id); err != nil {
			return err
		}
		if err := audit.Log(r.Context(), tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenCreate,
			Detail: map[string]any{"token_id": id, "scope": scope, "oauth_client": c.ID}}); err != nil {
			return err
		}
		for _, ws := range sortedKeys(spaces) {
			// The user may have left the workspace meanwhile: it stays off.
			err := setSpace(r.Context(), tx, userID, id, ws, spaces[ws])
			if err != nil && !errors.Is(err, errNoWorkspace) && !errors.Is(err, errFreePlan) && !errors.Is(err, errViewerPropose) {
				return err
			}
		}
		return nil
	})
	if err == nil && replay != "" {
		err = replay
	}
	if err == nil {
		h.cfg.Log.Info("oauth app connected", "client_name", c.Name, "scope", scope)
	}
	h.tokenReply(w, access, refresh, scope, err)
}

func newRefresh() (string, []byte) {
	tok, _ := newToken()
	rt := refreshPrefix + tok[len(tokenPrefix):]
	return rt, hashToken(rt)
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request, c oauthClient) {
	rt := r.PostForm.Get("refresh_token")
	if !strings.HasPrefix(rt, refreshPrefix) || len(rt) != len(refreshPrefix)+43 {
		h.cfg.Log.Warn("oauth token refused", "reason", "malformed refresh token", "client_name", c.Name)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "The refresh token is invalid.")
		return
	}
	now := h.now()
	hash := hashToken(rt)
	var access, refresh, scope string
	var reused grantError // set when the revoke below must commit
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var id string
		var accessHash, refreshHash []byte
		access, accessHash = newToken()
		refresh, refreshHash = newRefresh()
		if c.SecretHash != nil {
			refresh, refreshHash = rt, hash // a client with a secret keeps its refresh token
		}
		err := tx.QueryRow(r.Context(), `UPDATE mcp_tokens SET token_hash = $3, hint = $4, refresh_hash = $5,
			prev_refresh_hash = CASE WHEN refresh_hash = $5 THEN prev_refresh_hash ELSE refresh_hash END,
			access_expires_at = $6, expires_at = $7
			WHERE refresh_hash = $1 AND oauth_client_id = $2 AND revoked_at IS NULL AND expires_at > $8
			RETURNING id::text, scope`, hash, c.ID, accessHash, access[len(access)-4:], refreshHash, now.Add(accessTTL), now.Add(grantTTL), now).
			Scan(&id, &scope)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// A refresh token that was already rotated away: someone else may
		// hold it, so end the grant.
		var userID string
		err = tx.QueryRow(r.Context(), `UPDATE mcp_tokens SET revoked_at = $2 WHERE prev_refresh_hash = $1 AND revoked_at IS NULL
			RETURNING id::text, user_id::text`, hash, now).Scan(&id, &userID)
		if err == nil {
			if err := audit.Log(r.Context(), tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenRevoke,
				Detail: map[string]any{"token_id": id, "reason": "oauth_refresh_reuse"}}); err != nil {
				return err
			}
			reused = grantError("The refresh token was already used, so this connection was ended. Connect the app again.")
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return grantError("The refresh token is invalid, expired or revoked.")
	})
	if err == nil && reused != "" {
		err = reused
	}
	h.tokenReply(w, access, refresh, scope, err)
}

func oauthScope(scope string) string {
	switch scope {
	case "write":
		return scopeRead + " " + scopeWrite
	case "propose":
		return scopeRead + " " + scopePropose
	}
	return scopeRead
}

// access is the consent page's preselected choice: what the app asked for.
func (a authRequest) access() string {
	switch {
	case a.WantWrite:
		return "write"
	case a.WantPropose:
		return "propose"
	}
	return "read"
}

func (h *Handler) tokenReply(w http.ResponseWriter, access, refresh, scope string, err error) {
	var ge grantError
	if errors.As(err, &ge) {
		h.cfg.Log.Warn("oauth token refused", "reason", ge.Error())
		oauthError(w, http.StatusBadRequest, "invalid_grant", ge.Error())
		return
	}
	if err != nil {
		h.fail(w, "oauth token", err)
		return
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(accessTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         oauthScope(scope),
	})
}

// RunCleanup, every hour, deletes old authorization codes and registered
// clients older than 30 days that have no live grant.
func (h *Handler) RunCleanup(ctx context.Context) {
	if !h.oauthOn() {
		return
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		now := h.now()
		if _, err := h.db.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < $1`, now.Add(-24*time.Hour)); err != nil {
			h.cfg.Log.Warn("oauth cleanup", "err", err)
		}
		if _, err := h.db.Exec(ctx, `DELETE FROM oauth_clients c WHERE c.kind = 'registered' AND c.created_at < $1
			AND NOT EXISTS (SELECT 1 FROM mcp_tokens t WHERE t.oauth_client_id = c.id AND t.revoked_at IS NULL AND t.expires_at > $2)`,
			now.Add(-30*24*time.Hour), now); err != nil {
			h.cfg.Log.Warn("oauth cleanup", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
