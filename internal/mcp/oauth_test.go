package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/identity"
)

func TestValidRedirect(t *testing.T) {
	for _, ok := range []string{"https://claude.ai/api/mcp/auth_callback", "http://localhost:3334/callback", "http://127.0.0.1/cb", "http://[::1]:8080/cb"} {
		if !validRedirect(ok) {
			t.Errorf("%s should be allowed", ok)
		}
	}
	for _, bad := range []string{"", "http://example.com/cb", "javascript:alert(1)", "https://claude.ai/cb#x", "https://user@claude.ai/cb",
		"cursor://anysphere/cb", "https:///cb", "https://a;b.example/cb", "data:text/html,hi", "//claude.ai/cb"} {
		if validRedirect(bad) {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for _, bad := range []string{"127.0.0.1:443", "10.1.2.3:443", "192.168.1.1:443", "169.254.169.254:80", "[::1]:443", "100.64.0.1:443", "[fd00::1]:443", "0.0.0.0:443"} {
		if publicAddr("tcp", bad, nil) == nil {
			t.Errorf("%s should be refused", bad)
		}
	}
	if err := publicAddr("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}
}

func TestMetadataClientID(t *testing.T) {
	if !metadataClientID("https://claude.ai/oauth/mcp-oauth-client-metadata") {
		t.Error("metadata URL not recognised")
	}
	for _, bad := range []string{"https://claude.ai", "https://claude.ai/", "http://claude.ai/meta", "shzc_abc", "https://claude.ai/m#x"} {
		if metadataClientID(bad) {
			t.Errorf("%q isn't a metadata client ID", bad)
		}
	}
}

// ---------- integration ----------

const testRedirect = "https://app.example/callback"

// withOAuth turns OAuth on: the browser session is X-Test-User, with CSRF
// token "csrf-<user>"; X-Test-Pending marks a session waiting for a device.
func (e *env) withOAuth() *[]string {
	e.t.Helper()
	var next []string
	cfg := e.cfg
	cfg.Browser = func(r *http.Request) (identity.Browser, bool, error) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			return identity.Browser{}, false, nil
		}
		var email string
		if err := e.pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, id).Scan(&email); err != nil {
			return identity.Browser{}, false, err
		}
		return identity.Browser{Identity: identity.Identity{UserID: id, Email: email}, CSRF: "csrf-" + id,
			Pending: r.Header.Get("X-Test-Pending") != ""}, true, nil
	}
	cfg.RememberNext = func(_ http.ResponseWriter, p string) { next = append(next, p) }
	e.h = New(e.pool, cfg)
	e.h.now = func() time.Time { return e.now }
	e.h.fetchMetadata = func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	e.srv.Close()
	e.srv = httptest.NewServer(e.h)
	e.t.Cleanup(e.srv.Close)
	return &next
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (e *env) do(req *http.Request) (*http.Response, string) {
	e.t.Helper()
	resp, err := noRedirect.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) get(path, user string) (*http.Response, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	return e.do(req)
}

func (e *env) form(path, user string, v url.Values, hdr ...string) (*http.Response, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	return e.do(req)
}

func (e *env) register(body map[string]any) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/oauth/register", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	resp, out := e.do(req)
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return resp.StatusCode, m
}

func (e *env) publicClient() string {
	e.t.Helper()
	code, m := e.register(map[string]any{"client_name": "Test App", "redirect_uris": []string{testRedirect}, "token_endpoint_auth_method": "none"})
	if code != http.StatusCreated {
		e.t.Fatalf("register: %d %v", code, m)
	}
	if _, has := m["client_secret"]; has {
		e.t.Fatal("public client got a secret")
	}
	return m["client_id"].(string)
}

func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 20) + "-._~0123456789abcdefghijklmnop"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authQuery(client, challenge string, extra ...string) url.Values {
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {testRedirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"st-1"},
		"resource": {"https://note.example/mcp"}, "scope": {"notes:read notes:write"}}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i+1] == "" {
			q.Del(extra[i])
		} else {
			q.Set(extra[i], extra[i+1])
		}
	}
	return q
}

// consent submits the consent form and returns the redirect's query.
func (e *env) consent(user string, q url.Values, access string) url.Values {
	e.t.Helper()
	v := url.Values{}
	for k, vs := range q {
		v[k] = vs
	}
	v.Set("csrf", "csrf-"+user)
	v.Set("decision", "allow")
	v.Set("access", access)
	resp, body := e.form("/oauth/authorize", user, v, "Origin", "https://note.example")
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("consent: %d %s", resp.StatusCode, body)
	}
	loc, _ := url.Parse(continueURL(e.t, body))
	if !strings.HasPrefix(loc.String(), testRedirect+"?") {
		e.t.Fatalf("redirected to %s", loc)
	}
	return loc.Query()
}

// continueURL reads where a consent answer page goes on to. The meta
// refresh and the Continue link must agree.
func continueURL(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`<meta http-equiv="refresh" content="0;url=([^"]+)">`).FindStringSubmatch(body)
	l := regexp.MustCompile(`<a class="auth-btn" href="([^"]+)">Continue</a>`).FindStringSubmatch(body)
	if m == nil || l == nil || html.UnescapeString(m[1]) != html.UnescapeString(l[1]) {
		t.Fatalf("no continue page: %s", body)
	}
	return html.UnescapeString(l[1])
}

type tokenOut struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	Type      string `json:"token_type"`
	ExpiresIn int    `json:"expires_in"`
	Scope     string `json:"scope"`
	Error     string `json:"error"`
}

func (e *env) token(v url.Values) (int, tokenOut) {
	e.t.Helper()
	resp, body := e.form("/oauth/token", "", v)
	var out tokenOut
	_ = json.Unmarshal([]byte(body), &out)
	return resp.StatusCode, out
}

// connect runs the whole flow for user and returns the tokens.
func (e *env) connect(user, client, access string) tokenOut {
	e.t.Helper()
	verifier, challenge := pkce()
	back := e.consent(user, authQuery(client, challenge), access)
	code, out := e.token(url.Values{"grant_type": {"authorization_code"}, "code": {back.Get("code")}, "client_id": {client},
		"redirect_uri": {testRedirect}, "code_verifier": {verifier}, "resource": {"https://note.example/mcp"}})
	if code != http.StatusOK {
		e.t.Fatalf("token: %d %+v", code, out)
	}
	return out
}

func (e *env) oauthTools(token string) (int, string) {
	e.t.Helper()
	resp, b := e.rpc(token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	return resp.StatusCode, string(b)
}

func TestOAuthMetadataAndChallenge(t *testing.T) {
	e := setup(t)
	// Off (no Browser): the old challenge, no metadata.
	resp, _ := e.rpc("", `{}`)
	if resp.Header.Get("WWW-Authenticate") != `Bearer realm="shazydoc"` {
		t.Fatalf("challenge with OAuth off: %q", resp.Header.Get("WWW-Authenticate"))
	}
	if r, _ := e.get("/.well-known/oauth-authorization-server", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("metadata with OAuth off: %d", r.StatusCode)
	}

	e.withOAuth()
	resp, _ = e.rpc("", `{}`)
	want := `Bearer resource_metadata="https://note.example/.well-known/oauth-protected-resource/mcp", scope="notes:read"`
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != want {
		t.Fatalf("challenge: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	resp, _ = e.rpc("shz_mcp_nope", `{}`)
	if !strings.HasSuffix(resp.Header.Get("WWW-Authenticate"), `, error="invalid_token"`) {
		t.Fatalf("bad token challenge: %q", resp.Header.Get("WWW-Authenticate"))
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		r, body := e.get(p, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		if r.StatusCode != http.StatusOK || m["resource"] != "https://note.example/mcp" ||
			m["authorization_servers"].([]any)[0] != "https://note.example" || r.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %d %s", p, r.StatusCode, body)
		}
	}
	r, body := e.get("/.well-known/oauth-authorization-server", "")
	var as map[string]any
	_ = json.Unmarshal([]byte(body), &as)
	if r.StatusCode != http.StatusOK || as["issuer"] != "https://note.example" || as["token_endpoint"] != "https://note.example/oauth/token" ||
		as["code_challenge_methods_supported"].([]any)[0] != "S256" || as["client_id_metadata_document_supported"] != true {
		t.Fatalf("server metadata: %s", body)
	}
}

func TestOAuthFlow(t *testing.T) {
	e := setup(t)
	next := e.withOAuth()
	u := e.user("ana@example.com")
	e.note(u, "11111111-1111-4111-8111-111111111111", "Plan", "hello", nil, false, false)
	client := e.publicClient()
	_, challenge := pkce()
	q := authQuery(client, challenge)

	// Signed out: a sign-in page, and the way back is remembered.
	r, body := e.get("/oauth/authorize?"+q.Encode(), "")
	if r.StatusCode != http.StatusOK || !strings.Contains(body, "Sign in to connect Test App") || !strings.Contains(body, "Sign-in isn't set up") || strings.Contains(body, "email") {
		t.Fatalf("sign-in page: %d %s", r.StatusCode, body)
	}
	e.h.cfg.GoogleSignIn = true
	if _, body = e.get("/oauth/authorize?"+q.Encode(), ""); !strings.Contains(body, `href="/auth/google/start"`) || strings.Contains(body, "email") {
		t.Fatalf("sign-in page with Google: %s", body)
	}
	if len(*next) != 2 || (*next)[0] != "/oauth/authorize?"+q.Encode() {
		t.Fatalf("remembered %v", *next)
	}

	// Signed in: the consent page. Its form posts here only.
	r, body = e.get("/oauth/authorize?"+q.Encode(), u)
	if r.StatusCode != http.StatusOK || !strings.Contains(body, "Connect Test App to Shazydoc") || !strings.Contains(body, `value="csrf-`+u+`"`) ||
		!strings.Contains(body, `value="write" checked`) || !strings.Contains(body, "app.example") {
		t.Fatalf("consent page: %d %s", r.StatusCode, body)
	}
	if csp := r.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "form-action 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP: %s", csp)
	}

	tok := e.connect(u, client, "write")
	if tok.Type != "Bearer" || tok.ExpiresIn != 3600 || tok.Scope != "notes:read notes:write" || !wellFormed(tok.Access) || !strings.HasPrefix(tok.Refresh, refreshPrefix) {
		t.Fatalf("token response: %+v", tok)
	}
	if code, list := e.oauthTools(tok.Access); code != http.StatusOK || !strings.Contains(list, "update_doc") {
		t.Fatalf("tools with OAuth token: %d %s", code, list)
	}

	// Listed in AI access as a connected app, without Rotate.
	_, b := e.api(u, http.MethodGet, "/api/mcp/tokens", nil)
	var listed struct {
		Tokens []Token `json:"tokens"`
		OAuth  bool    `json:"oauth"`
	}
	_ = json.Unmarshal(b, &listed)
	if len(listed.Tokens) != 1 || listed.Tokens[0].App != "Test App" || listed.Tokens[0].Scope != "write" || !listed.OAuth {
		t.Fatalf("listed: %s", b)
	}
	if code, _ := e.api(u, http.MethodPost, "/api/mcp/tokens/"+listed.Tokens[0].ID+"/rotate", nil); code != http.StatusNotFound {
		t.Fatalf("rotate of an OAuth grant: %d", code)
	}

	// Refresh rotates both tokens; the old access token stops working.
	code, tok2 := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}, "client_id": {client}})
	if code != http.StatusOK || tok2.Access == tok.Access || tok2.Refresh == tok.Refresh {
		t.Fatalf("refresh: %d %+v", code, tok2)
	}
	if code, _ := e.oauthTools(tok.Access); code != http.StatusUnauthorized {
		t.Fatalf("old access token: %d", code)
	}
	if code, _ := e.oauthTools(tok2.Access); code != http.StatusOK {
		t.Fatalf("new access token: %d", code)
	}

	// The access token expires after an hour; a refresh brings it back.
	e.now = e.now.Add(61 * time.Minute)
	if code, _ := e.oauthTools(tok2.Access); code != http.StatusUnauthorized {
		t.Fatalf("expired access token: %d", code)
	}
	code, tok3 := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2.Refresh}, "client_id": {client}})
	if code != http.StatusOK {
		t.Fatalf("refresh after expiry: %d %+v", code, tok3)
	}

	// Reusing a rotated refresh token ends the grant.
	code, out := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2.Refresh}, "client_id": {client}})
	if code != http.StatusBadRequest || out.Error != "invalid_grant" {
		t.Fatalf("refresh reuse: %d %+v", code, out)
	}
	if code, _ := e.oauthTools(tok3.Access); code != http.StatusUnauthorized {
		t.Fatalf("grant still works after refresh reuse: %d", code)
	}
	var audits int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'mcp_token.revoke' AND detail->>'reason' = 'oauth_refresh_reuse'`).Scan(&audits)
	if audits != 1 {
		t.Fatalf("refresh reuse audit rows: %d", audits)
	}
}

func TestOAuthCodeChecks(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	u := e.user("ben@example.com")
	client := e.publicClient()
	other := e.publicClient()
	verifier, challenge := pkce()

	exchange := func(code, cid, ver string) (int, tokenOut) {
		return e.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {cid},
			"redirect_uri": {testRedirect}, "code_verifier": {ver}})
	}
	back := e.consent(u, authQuery(client, challenge), "read")
	if back.Get("state") != "st-1" || back.Get("iss") != "https://note.example" {
		t.Fatalf("redirect params: %v", back)
	}
	if c, out := exchange(back.Get("code"), client, verifier+"x"); c != http.StatusBadRequest || out.Error != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %+v", c, out)
	}
	if c, out := exchange(back.Get("code"), other, verifier); c != http.StatusBadRequest || out.Error != "invalid_grant" {
		t.Fatalf("other client: %d %+v", c, out)
	}
	c, tok := exchange(back.Get("code"), client, verifier)
	if c != http.StatusOK || tok.Scope != "notes:read" {
		t.Fatalf("exchange: %d %+v", c, tok)
	}
	if code, list := e.oauthTools(tok.Access); code != http.StatusOK || strings.Contains(list, "update_doc") {
		t.Fatalf("read-only grant tools: %d %s", code, list)
	}
	// A second use of the code fails and revokes the grant.
	if c, _ := exchange(back.Get("code"), client, verifier); c != http.StatusBadRequest {
		t.Fatalf("code reuse: %d", c)
	}
	if code, _ := e.oauthTools(tok.Access); code != http.StatusUnauthorized {
		t.Fatalf("grant still works after code reuse: %d", code)
	}

	// Codes expire.
	back = e.consent(u, authQuery(client, challenge), "read")
	e.now = e.now.Add(6 * time.Minute)
	if c, _ := exchange(back.Get("code"), client, verifier); c != http.StatusBadRequest {
		t.Fatalf("expired code: %d", c)
	}
	// Wrong resource at the token endpoint.
	if c, out := e.token(url.Values{"grant_type": {"authorization_code"}, "code": {"x"}, "client_id": {client}, "code_verifier": {verifier},
		"resource": {"https://evil.example/mcp"}}); c != http.StatusBadRequest || out.Error != "invalid_target" {
		t.Fatalf("resource: %d %+v", c, out)
	}
	if c, out := e.token(url.Values{"grant_type": {"password"}, "client_id": {client}}); c != http.StatusBadRequest || out.Error != "unsupported_grant_type" {
		t.Fatalf("grant type: %d %+v", c, out)
	}
	if c, out := e.token(url.Values{"grant_type": {"authorization_code"}, "client_id": {"shzc_unknown"}}); c != http.StatusUnauthorized || out.Error != "invalid_client" {
		t.Fatalf("unknown client: %d %+v", c, out)
	}
}

func TestOAuthAuthorizeErrors(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	u := e.user("cy@example.com")
	client := e.publicClient()
	_, challenge := pkce()

	// Never redirect to an address the client didn't register.
	for _, q := range []url.Values{
		authQuery(client, challenge, "redirect_uri", "https://evil.example/cb"),
		authQuery("shzc_nobody", challenge),
		authQuery("", challenge, "client_id", ""),
	} {
		r, body := e.get("/oauth/authorize?"+q.Encode(), u)
		if r.StatusCode != http.StatusBadRequest || r.Header.Get("Location") != "" || !strings.Contains(body, "connect this app") {
			t.Fatalf("bad client/redirect: %d %q %s", r.StatusCode, r.Header.Get("Location"), body)
		}
	}
	// Other errors go back to the app.
	for want, q := range map[string]url.Values{
		"invalid_request":           authQuery(client, challenge, "code_challenge_method", "plain"),
		"invalid_target":            authQuery(client, challenge, "resource", "https://note.example/other"),
		"unsupported_response_type": authQuery(client, challenge, "response_type", "token"),
	} {
		r, _ := e.get("/oauth/authorize?"+q.Encode(), u)
		loc, _ := url.Parse(r.Header.Get("Location"))
		if r.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc.String(), testRedirect) || loc.Query().Get("error") != want {
			t.Fatalf("%s: %d %s", want, r.StatusCode, loc)
		}
	}
	// Cancel.
	v := authQuery(client, challenge)
	v.Set("csrf", "csrf-"+u)
	v.Set("decision", "deny")
	_, body := e.form("/oauth/authorize", u, v)
	if loc, _ := url.Parse(continueURL(t, body)); loc.Query().Get("error") != "access_denied" {
		t.Fatalf("cancel: %s", loc)
	}
	// A wrong CSRF token or another site's form gets nothing.
	v.Set("decision", "allow")
	v.Set("access", "read")
	v.Set("csrf", "nope")
	if r, _ := e.form("/oauth/authorize", u, v); r.StatusCode != http.StatusForbidden {
		t.Fatalf("bad CSRF: %d", r.StatusCode)
	}
	v.Set("csrf", "csrf-"+u)
	if r, _ := e.form("/oauth/authorize", u, v, "Origin", "https://evil.example"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site form: %d", r.StatusCode)
	}
	// A session waiting for a device slot can't consent.
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/oauth/authorize?"+authQuery(client, challenge).Encode(), nil)
	req.Header.Set("X-Test-User", u)
	req.Header.Set("X-Test-Pending", "1")
	if _, body := e.do(req); !strings.Contains(body, "device limit") {
		t.Fatalf("pending session: %s", body)
	}
}

func TestOAuthPlanLimits(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	free := e.user("free@example.com")
	nosync := e.user("nosync@example.com")
	client := e.publicClient()
	verifier, challenge := pkce()

	_, body := e.get("/oauth/authorize?"+authQuery(client, challenge).Encode(), nosync)
	if !strings.Contains(body, "needs a plan with cloud sync") || strings.Contains(body, `value="allow"`) {
		t.Fatalf("no-sync consent: %s", body)
	}
	// Free: one personal token. A code issued before the limit was reached
	// still can't go past it.
	early := e.consent(free, authQuery(client, challenge), "read")
	e.connect(free, client, "read")
	_, body = e.get("/oauth/authorize?"+authQuery(client, challenge).Encode(), free)
	if !strings.Contains(body, "Your plan includes 1 personal AI token") || strings.Contains(body, `value="allow"`) {
		t.Fatalf("free consent at the limit: %s", body)
	}
	c, out := e.token(url.Values{"grant_type": {"authorization_code"}, "code": {early.Get("code")}, "client_id": {client},
		"code_verifier": {verifier}})
	if c != http.StatusBadRequest || out.Error != "invalid_grant" {
		t.Fatalf("exchange past the limit: %d %+v", c, out)
	}
	// A pasted token keeps working beside OAuth.
	paid := e.user("paid@example.com")
	_, pasted := e.createToken(paid, 30)
	if code, _ := e.oauthTools(pasted); code != http.StatusOK {
		t.Fatalf("pasted token: %d", code)
	}
}

func TestOAuthRegistration(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	for _, body := range []map[string]any{
		{"redirect_uris": []string{"http://evil.example/cb"}},
		{"redirect_uris": []string{}},
		{"redirect_uris": []string{testRedirect}, "grant_types": []string{"client_credentials"}},
		{"redirect_uris": []string{testRedirect}, "token_endpoint_auth_method": "private_key_jwt"},
	} {
		if code, m := e.register(body); code != http.StatusBadRequest {
			t.Fatalf("register %v: %d %v", body, code, m)
		}
	}
	// No method means client_secret_basic (RFC 7591): a secret is issued
	// and required.
	code, m := e.register(map[string]any{"client_name": "Confidential <b>", "redirect_uris": []string{testRedirect}})
	if code != http.StatusCreated || m["client_secret"] == nil || m["token_endpoint_auth_method"] != "client_secret_basic" {
		t.Fatalf("confidential register: %d %v", code, m)
	}
	id, secret := m["client_id"].(string), m["client_secret"].(string)
	u := e.user("dee@example.com")
	verifier, challenge := pkce()
	_, page := e.get("/oauth/authorize?"+authQuery(id, challenge).Encode(), u)
	if strings.Contains(page, "<b>") || !strings.Contains(page, "Confidential &lt;b&gt;") {
		t.Fatal("client name not escaped")
	}
	back := e.consent(u, authQuery(id, challenge), "read")
	v := url.Values{"grant_type": {"authorization_code"}, "code": {back.Get("code")}, "client_id": {id}, "code_verifier": {verifier}}
	if c, out := e.token(v); c != http.StatusUnauthorized || out.Error != "invalid_client" {
		t.Fatalf("missing secret: %d %+v", c, out)
	}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/oauth/token", strings.NewReader(url.Values{"grant_type": {"authorization_code"},
		"code": {back.Get("code")}, "code_verifier": {verifier}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(id, secret)
	if r, body := e.do(req); r.StatusCode != http.StatusOK {
		t.Fatalf("basic auth: %d %s", r.StatusCode, body)
	}
}

func TestOAuthMetadataDocumentClient(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	u := e.user("eve@example.com")
	const cid = "https://client.example/oauth/metadata.json"
	doc := map[string]any{"client_id": cid, "client_name": "Doc Client", "redirect_uris": []string{testRedirect}, "token_endpoint_auth_method": "none"}
	fetches := 0
	e.h.fetchMetadata = func(_ context.Context, u string) ([]byte, error) {
		fetches++
		if u != cid {
			return nil, errors.New("wrong URL")
		}
		return json.Marshal(doc)
	}
	_, challenge := pkce()
	_, body := e.get("/oauth/authorize?"+authQuery(cid, challenge).Encode(), u)
	if !strings.Contains(body, "Connect Doc Client to Shazydoc") || !strings.Contains(body, cid) || strings.Contains(body, "hasn't verified") {
		t.Fatalf("metadata client consent: %s", body)
	}
	tok := e.connect(u, cid, "read")
	if code, _ := e.oauthTools(tok.Access); code != http.StatusOK {
		t.Fatalf("metadata client token: %d", code)
	}
	if fetches != 1 {
		t.Fatalf("document fetched %d times, want 1 (cached)", fetches)
	}
	// A document whose client_id doesn't match its URL is refused.
	doc["client_id"] = "https://other.example/meta"
	const cid2 = "https://client.example/oauth/other.json"
	e.h.fetchMetadata = func(context.Context, string) ([]byte, error) { return json.Marshal(doc) }
	r, body := e.get("/oauth/authorize?"+authQuery(cid2, challenge).Encode(), u)
	if r.StatusCode != http.StatusBadRequest || r.Header.Get("Location") != "" {
		t.Fatalf("mismatched document: %d %s", r.StatusCode, body)
	}
}

// The Gemini app registers six Google callbacks with client_secret_post,
// and its client keeps the same refresh token (persistent linking).
func TestOAuthGeminiClient(t *testing.T) {
	e := setup(t)
	e.withOAuth()
	var uris []string
	for _, host := range []string{"oauth-redirect", "oauth-redirect-sandbox", "oauth-redirect-test"} {
		for _, p := range []string{"r", "a"} {
			uris = append(uris, "https://"+host+".googleusercontent.com/"+p+"/user_bound_custom-mcp-123-shazydoc")
		}
	}
	code, m := e.register(map[string]any{"client_name": "Google", "redirect_uris": uris, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "client_secret_post"})
	if code != http.StatusCreated || m["client_secret"] == nil {
		t.Fatalf("register: %d %v", code, m)
	}
	id, secret := m["client_id"].(string), m["client_secret"].(string)
	if code, _ := e.register(map[string]any{"redirect_uris": append(append([]string{}, uris...), uris...)}); code != http.StatusBadRequest {
		t.Fatalf("12 redirect URIs: %d", code)
	}

	u := e.user("gem@example.com")
	verifier, challenge := pkce()
	// The Gemini app sends a state of about 1,100 characters.
	state := strings.Repeat("AbC-_9", 190)
	q := authQuery(id, challenge, "redirect_uri", uris[0], "resource", "", "scope", "", "state", state)
	if r, body := e.get("/oauth/authorize?"+q.Encode(), u); r.StatusCode != http.StatusOK || !strings.Contains(body, `name="access"`) {
		t.Fatalf("authorize with a long state: %d %s", r.StatusCode, body)
	}
	tooLong := authQuery(id, challenge, "redirect_uri", uris[0], "state", strings.Repeat("s", maxState+1))
	if r, _ := e.get("/oauth/authorize?"+tooLong.Encode(), u); r.StatusCode != http.StatusSeeOther ||
		!strings.Contains(r.Header.Get("Location"), "error=invalid_request") {
		t.Fatalf("state over the limit: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	q.Set("csrf", "csrf-"+u)
	q.Set("decision", "allow")
	q.Set("access", "read")
	r, body := e.form("/oauth/authorize", u, q, "Origin", "https://note.example")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("consent: %d %s", r.StatusCode, body)
	}
	loc, _ := url.Parse(continueURL(t, body))
	if !strings.HasPrefix(loc.String(), uris[0]+"?") {
		t.Fatalf("back to %s", loc)
	}
	back := loc.Query()
	if back.Get("state") != state {
		t.Fatalf("state came back as %d characters", len(back.Get("state")))
	}
	tok := func(v url.Values) tokenOut {
		t.Helper()
		v.Set("client_id", id)
		v.Set("client_secret", secret)
		c, out := e.token(v)
		if c != http.StatusOK {
			t.Fatalf("token %v: %d %+v", v.Get("grant_type"), c, out)
		}
		return out
	}
	first := tok(url.Values{"grant_type": {"authorization_code"}, "code": {back.Get("code")}, "redirect_uri": {uris[0]}, "code_verifier": {verifier}})
	a := tok(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {first.Refresh}})
	b := tok(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {first.Refresh}})
	if a.Refresh != first.Refresh || b.Refresh != first.Refresh || a.Access == b.Access {
		t.Fatalf("refresh: %+v %+v %+v", first, a, b)
	}
	if c, _ := e.oauthTools(b.Access); c != http.StatusOK {
		t.Fatalf("tools with the new access token: %d", c)
	}
}
