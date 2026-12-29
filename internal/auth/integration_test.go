package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/db"
)

// These tests need a real PostgreSQL. Set TEST_DATABASE_URL to a database
// they may wipe, e.g. postgres://postgres:postgres@localhost:5432/shazydoc_test.

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	svc  *Service
	srv  *httptest.Server
	// claims is what the stand-in for Google's token endpoint answers for each
	// authorization code.
	claims map[string]googleClaims
}

type googleClaims struct {
	Sub, Email, Name string
	Unverified       bool
	nonce, challenge string
}

func setup(t *testing.T) *env {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if applied, err := db.Migrate(ctx, pool); err != nil || len(applied) == 0 {
		t.Fatalf("migrate: %v %v", applied, err)
	}
	if applied, err := db.Migrate(ctx, pool); err != nil || len(applied) != 0 {
		t.Fatalf("second migrate should be a no-op: %v %v", applied, err)
	}
	e := &env{t: t, pool: pool, claims: map[string]googleClaims{}}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.svc.ServeHTTP(w, r) }))
	t.Cleanup(e.srv.Close)
	cfg := Config{PublicURL: e.srv.URL, GoogleClientID: "client-1", GoogleClientSecret: "secret-1"}
	e.svc = New(cfg, pool, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	google := httptest.NewServer(http.HandlerFunc(e.googleToken))
	t.Cleanup(google.Close)
	e.svc.google.tokenURL = google.URL
	return e
}

// googleToken checks the exchange the way Google does (secret and PKCE).
func (e *env) googleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	c, ok := e.claims[r.PostForm.Get("code")]
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || r.PostForm.Get("client_secret") != "secret-1" || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idToken(map[string]any{
		"iss": "https://accounts.google.com", "aud": "client-1", "exp": time.Now().Unix() + 300,
		"sub": c.Sub, "email": c.Email, "email_verified": !c.Unverified, "name": c.Name, "nonce": c.nonce,
	})})
}

// browser keeps its own cookies (the __Host- cookie is Secure, which Go's
// cookiejar won't send over plain http, so they're tracked by hand).
type browser struct {
	e       *env
	ua      string
	cookies map[string]string
	csrf    string
}

func (e *env) browser(ua string) *browser {
	return &browser{e: e, ua: ua, cookies: map[string]string{}}
}

func (b *browser) do(method, path string, body io.Reader, hdr map[string]string) *http.Response {
	b.e.t.Helper()
	req, _ := http.NewRequest(method, b.e.srv.URL+path, body)
	req.Header.Set("User-Agent", b.ua)
	if method != http.MethodGet {
		req.Header.Set("Origin", b.e.srv.URL)
	}
	if b.csrf != "" {
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	for _, ck := range resp.Cookies() {
		if ck.MaxAge < 0 {
			delete(b.cookies, ck.Name)
		} else {
			b.cookies[ck.Name] = ck.Value
		}
	}
	return resp
}

func readBody(resp *http.Response) string {
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func (b *browser) me() meResponse {
	b.e.t.Helper()
	resp := b.do(http.MethodGet, "/api/me", nil, nil)
	var m meResponse
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		b.e.t.Fatal(err)
	}
	resp.Body.Close()
	b.csrf = m.CSRFToken
	return m
}

// startGoogle opens /auth/google/start and returns the state and a code the
// token endpoint will answer with c.
func (b *browser) startGoogle(c googleClaims) (state, code string) {
	b.e.t.Helper()
	resp := b.do(http.MethodGet, "/auth/google/start", nil, nil)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	q := loc.Query()
	if resp.StatusCode != http.StatusFound || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("redirect_uri") != b.e.srv.URL+"/auth/google/callback" {
		b.e.t.Fatalf("start: %d %s", resp.StatusCode, loc)
	}
	c.nonce, c.challenge = q.Get("nonce"), q.Get("code_challenge")
	code = newToken()
	b.e.claims[code] = c
	return q.Get("state"), code
}

func (b *browser) callback(query string) *http.Response {
	return b.do(http.MethodGet, "/auth/google/callback?"+query, nil, nil)
}

// google goes through the whole sign-in and returns where it ended.
func (b *browser) google(c googleClaims) string {
	b.e.t.Helper()
	state, code := b.startGoogle(c)
	return b.callback("code=" + code + "&state=" + state).Header.Get("Location")
}

func (b *browser) signIn(email string) {
	b.e.t.Helper()
	if to := b.google(googleClaims{Sub: "sub-" + email, Email: email}); to != "/?account=signed-in" {
		b.e.t.Fatalf("sign in as %s went to %s", email, to)
	}
	b.me()
}

const (
	uaMac     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	uaIPhone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"
	uaWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0"
	uaLinux   = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
)

func TestSignInAndOut(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	if m := b.me(); m.User != nil {
		t.Fatal("should start signed out")
	}
	state, code := b.startGoogle(googleClaims{Sub: "g-1", Email: "Ucup@Example.com", Name: "Ucup"})
	resp := b.callback("code=" + code + "&state=" + state)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/?account=signed-in" {
		t.Fatalf("callback: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	sc := strings.Join(resp.Header.Values("Set-Cookie"), "\n")
	sc = sc[strings.Index(sc, sessionCookie+"="):]
	for _, want := range []string{"HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie missing %q: %s", want, sc)
		}
	}
	m := b.me()
	if m.User == nil || m.User.Email != "ucup@example.com" || m.User.Name != "Ucup" || m.Pending || len(m.Devices) != 1 || m.Devices[0].Name != "Chrome on macOS" || m.Devices[0].ID != m.DeviceID {
		t.Fatalf("me: %+v", m)
	}

	// Sign out ends the session on the server.
	cookie := b.cookies[sessionCookie]
	if resp := b.do(http.MethodPost, "/api/auth/logout", nil, nil); resp.StatusCode != 200 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	b.cookies[sessionCookie] = cookie // replay the old cookie
	if m := b.me(); m.User != nil {
		t.Fatal("old session must be dead after sign out")
	}
}

// Sign-in by email is gone: no route for it, not even for a link that an
// older version stored and that hasn't expired yet.
func TestNoSignInByEmail(t *testing.T) {
	e := setup(t)
	tok := newToken()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO magic_links (token_hash, email, expires_at) VALUES ($1, 'a@example.com', now() + interval '15 minutes')`, hashToken(tok)); err != nil {
		t.Fatal(err)
	}
	b := e.browser(uaMac)
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for _, r := range []*http.Response{
		b.do(http.MethodPost, "/api/auth/magic-link", strings.NewReader(`{"email":"a@example.com"}`), map[string]string{"Content-Type": "application/json"}),
		b.do(http.MethodGet, "/auth/verify?token="+tok, nil, nil),
		b.do(http.MethodPost, "/auth/verify", strings.NewReader("token="+tok), form),
		b.do(http.MethodPost, "/auth/dev", strings.NewReader("email=a@example.com"), form),
	} {
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s: %d", r.Request.Method, r.Request.URL.Path, r.StatusCode)
		}
	}
	if m := b.me(); m.User != nil {
		t.Fatal("signed in without Google")
	}
}

// An account from the time of sign-in links has no google_sub. The first
// Google sign-in with the same address must open that same account, with its
// notes and workspaces, and must not make a second one.
func TestGoogleOpensAccountFromEmailSignIn(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var id, ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ('old@example.com') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO notes (user_id, id, title, content_md, updated_at, version) VALUES ($1, 'note-0001', 'Mine', '# Mine', now(), 1)`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Team', $1, 'pro_team') RETURNING id::text`, id).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws, id); err != nil {
		t.Fatal(err)
	}

	// An address Google hasn't verified proves nothing and links nothing.
	stranger := e.browser(uaLinux)
	if to := stranger.google(googleClaims{Sub: "g-evil", Email: "old@example.com", Unverified: true}); to != "/?account=error" || stranger.me().User != nil {
		t.Fatalf("unverified address: %s", to)
	}
	var sub *string
	if err := e.pool.QueryRow(ctx, `SELECT google_sub FROM users WHERE id = $1`, id).Scan(&sub); err != nil || sub != nil {
		t.Fatalf("google_sub after an unverified address: %v %v", sub, err)
	}

	b := e.browser(uaMac)
	for range 2 { // the first links the account, the second finds it by google_sub
		if to := b.google(googleClaims{Sub: "g-old", Email: "Old@Example.com", Name: "Old User"}); to != "/?account=signed-in" {
			t.Fatalf("sign in: %s", to)
		}
		sess, _, err := e.svc.store.SessionByToken(ctx, hashToken(b.cookies[sessionCookie]))
		if err != nil || sess.ID != id || sess.Name != "Old User" {
			t.Fatalf("signed in to %+v (%v), want account %s", sess, err, id)
		}
	}
	var users, notes, member int
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM users),
		(SELECT count(*) FROM notes n JOIN users u ON u.id = n.user_id WHERE u.google_sub = 'g-old'),
		(SELECT count(*) FROM workspace_members m JOIN users u ON u.id = m.user_id WHERE u.google_sub = 'g-old')`).Scan(&users, &notes, &member); err != nil {
		t.Fatal(err)
	}
	if users != 1 || notes != 1 || member != 1 {
		t.Fatalf("users %d, notes %d, memberships %d; want 1 of each", users, notes, member)
	}
}

func TestCSRF(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	b.signIn("x@example.com")

	if resp := b.do(http.MethodPost, "/api/auth/logout", nil, map[string]string{"Origin": "https://evil.example.com"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", resp.StatusCode)
	}
	csrf := b.csrf
	b.csrf = ""
	if resp := b.do(http.MethodPost, "/api/auth/logout", nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF token: %d", resp.StatusCode)
	}
	b.csrf = "wrong"
	if resp := b.do(http.MethodPost, "/api/auth/logout", nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong CSRF token: %d", resp.StatusCode)
	}
	b.csrf = csrf
	if m := b.me(); m.User == nil {
		t.Fatal("blocked requests must not sign out")
	}
}

// A real browser posts a form with "Origin: null" because every response sets
// Referrer-Policy: no-referrer. Then Sec-Fetch-Site decides.
func TestNullOrigin(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	b.signIn("n@example.com")
	for site, want := range map[string]int{"cross-site": http.StatusForbidden, "same-site": http.StatusForbidden, "": http.StatusForbidden} {
		if resp := b.do(http.MethodPost, "/api/auth/logout", nil, map[string]string{"Origin": "null", "Sec-Fetch-Site": site}); resp.StatusCode != want {
			t.Fatalf("null origin, %q: %d", site, resp.StatusCode)
		}
	}
	if resp := b.do(http.MethodPost, "/api/auth/logout", nil, map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("null origin, same-origin: %d", resp.StatusCode)
	}
}

func TestSessionRotation(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	b.signIn("rot@example.com")
	old := b.cookies[sessionCookie]
	b.signIn("rot@example.com")
	if b.cookies[sessionCookie] == old {
		t.Fatal("sign-in must issue a new session token")
	}
	if m := b.me(); len(m.Devices) != 1 {
		t.Fatalf("signing in again on the same browser must not use another slot: %d devices", len(m.Devices))
	}
	stale := e.browser(uaMac)
	stale.cookies[sessionCookie] = old
	if m := stale.me(); m.User != nil {
		t.Fatal("the previous session must be revoked")
	}
}

func TestDeviceLimitAndRevoke(t *testing.T) {
	e := setup(t)
	const email = "devices@example.com"
	mac, phone, win, linux := e.browser(uaMac), e.browser(uaIPhone), e.browser(uaWindows), e.browser(uaLinux)
	mac.signIn(email)
	phone.signIn(email)
	win.signIn(email)

	// 4th device: signed in but pending, can only manage devices.
	linux.signIn(email)
	m := linux.me()
	if !m.Pending || len(m.Devices) != 3 || m.DeviceID != "" {
		t.Fatalf("4th device should be pending: %+v", m)
	}
	if resp := linux.do(http.MethodPost, "/api/devices/activate", nil, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("activate with no free slot: %d", resp.StatusCode)
	}

	// Revoking the Mac from the pending browser kills the Mac's session now.
	macID := mac.me().DeviceID
	if resp := linux.do(http.MethodDelete, "/api/devices/"+macID, nil, nil); resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, readBody(resp))
	}
	if m := mac.me(); m.User != nil {
		t.Fatal("revoked device must be signed out on the server")
	}
	if resp := linux.do(http.MethodPost, "/api/devices/activate", nil, nil); resp.StatusCode != 200 {
		t.Fatalf("activate: %d %s", resp.StatusCode, readBody(resp))
	}
	m = linux.me()
	if m.Pending || len(m.Devices) != 3 || m.DeviceID == "" {
		t.Fatalf("after activate: %+v", m)
	}

	// Another user can't revoke these devices (anti-IDOR).
	stranger := e.browser(uaMac)
	stranger.signIn("stranger@example.com")
	if resp := stranger.do(http.MethodDelete, "/api/devices/"+m.DeviceID, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign device revoke: %d", resp.StatusCode)
	}
	if resp := stranger.do(http.MethodDelete, "/api/devices/not-a-uuid", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("bad id: %d", resp.StatusCode)
	}
	if m := linux.me(); m.User == nil {
		t.Fatal("stranger must not affect this session")
	}

	// Revoking your own current device signs you out.
	if resp := phone.do(http.MethodDelete, "/api/devices/"+phone.me().DeviceID, nil, nil); resp.StatusCode != 200 {
		t.Fatalf("self revoke: %d", resp.StatusCode)
	}
	if _, ok := phone.cookies[sessionCookie]; ok {
		t.Fatal("self revoke should clear the cookie")
	}
	if n := len(linux.me().Devices); n != 2 {
		t.Fatalf("devices after self revoke: %d", n)
	}
}

// TestPlanDeviceLimit: the plan can allow fewer devices (Free: 1).
func TestPlanDeviceLimit(t *testing.T) {
	e := setup(t)
	e.svc.SetDeviceLimit(func(_ context.Context, _, email string) (int, error) {
		if strings.HasPrefix(email, "free@") {
			return 1, nil
		}
		return MaxDevices, nil
	})
	mac, phone := e.browser(uaMac), e.browser(uaIPhone)
	mac.signIn("free@example.com")
	if m := mac.me(); m.Pending || m.MaxDevices != 1 {
		t.Fatalf("first device: %+v", m)
	}
	phone.signIn("free@example.com")
	if m := phone.me(); !m.Pending || m.MaxDevices != 1 {
		t.Fatalf("second device should wait: %+v", m)
	}
	resp := phone.do(http.MethodPost, "/api/devices/activate", nil, nil)
	if body := readBody(resp); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "1 signed-in device") {
		t.Fatalf("activate: %d %s", resp.StatusCode, body)
	}
	if resp := phone.do(http.MethodDelete, "/api/devices/"+mac.me().DeviceID, nil, nil); resp.StatusCode != 200 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	if resp := phone.do(http.MethodPost, "/api/devices/activate", nil, nil); resp.StatusCode != 200 {
		t.Fatalf("activate after revoke: %d", resp.StatusCode)
	}
}

func TestGoogleSignIn(t *testing.T) {
	e := setup(t)
	user := googleClaims{Sub: "google-sub-1", Email: "Linked@Example.com", Name: "Linked User"}
	b := e.browser(uaWindows)
	if body := readBody(b.do(http.MethodGet, "/api/config", nil, nil)); !strings.Contains(body, `"google":true`) {
		t.Fatalf("config: %s", body)
	}

	// Wrong state is refused, and the attempt cookie is gone afterwards.
	state, code := b.startGoogle(user)
	if to := b.callback("code=" + code + "&state=wrong").Header.Get("Location"); to != "/?account=error" || b.me().User != nil {
		t.Fatalf("wrong state: %s", to)
	}
	if to := b.callback("code=" + code + "&state=" + state).Header.Get("Location"); to != "/?account=error" {
		t.Fatalf("second try with the same attempt: %s", to)
	}

	state, code = b.startGoogle(user)
	if to := b.callback("code=" + code + "&state=" + state).Header.Get("Location"); to != "/?account=signed-in" {
		t.Fatalf("callback: %s", to)
	}
	if m := b.me(); m.User == nil || m.User.Email != "linked@example.com" || len(m.Devices) != 1 {
		t.Fatalf("me after google: %+v", m)
	}
	// Replaying the callback (cookie already used) fails.
	if to := b.callback("code=" + code + "&state=" + state).Header.Get("Location"); to != "/?account=error" {
		t.Fatalf("replayed callback: %s", to)
	}

	// User cancelled at Google.
	state, _ = b.startGoogle(user)
	if to := e.browser(uaLinux).callback("error=access_denied&state=" + state).Header.Get("Location"); to != "/?account=error" {
		t.Fatalf("cancel without the attempt cookie: %s", to)
	}
	if to := b.callback("error=access_denied&state=" + state).Header.Get("Location"); to != "/?account=cancelled" {
		t.Fatalf("cancel: %s", to)
	}

	// The same email with a different Google account is refused.
	user.Sub = "google-sub-2"
	if to := e.browser(uaIPhone).google(user); to != "/?account=google-conflict" {
		t.Fatalf("conflict: %s", to)
	}
}

func TestIdentify(t *testing.T) {
	e := setup(t)
	const email = "sync@example.com"
	identify := func(b *browser, mutation bool, origin, csrf string) (User, int) {
		req := httptest.NewRequest(http.MethodPost, e.srv.URL+"/api/sync/push", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		for k, v := range b.cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		rec := httptest.NewRecorder()
		u, ok := e.svc.Identify(rec, req, mutation)
		if ok {
			return u, 0
		}
		return u, rec.Code
	}
	stranger := e.browser(uaMac)
	if _, code := identify(stranger, false, "", ""); code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", code)
	}
	mac := e.browser(uaMac)
	mac.signIn(email)
	if u, code := identify(mac, false, "", ""); code != 0 || u.Email != email || u.ID == "" {
		t.Fatalf("read with a session: %d %+v", code, u)
	}
	if _, code := identify(mac, true, e.srv.URL, ""); code != http.StatusForbidden {
		t.Fatalf("mutation without CSRF token: %d", code)
	}
	if _, code := identify(mac, true, "https://evil.example", mac.csrf); code != http.StatusForbidden {
		t.Fatalf("cross-site mutation: %d", code)
	}
	if _, code := identify(mac, true, e.srv.URL, mac.csrf); code != 0 {
		t.Fatalf("valid mutation: %d", code)
	}
	// A browser waiting for a device slot can't sync.
	for _, ua := range []string{uaIPhone, uaWindows} {
		e.browser(ua).signIn(email)
	}
	linux := e.browser(uaLinux)
	linux.signIn(email)
	if _, code := identify(linux, false, "", ""); code != http.StatusForbidden {
		t.Fatalf("pending session: %d", code)
	}
}

func TestSignInReturnsToOAuth(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	const back = "/oauth/authorize?client_id=shzc_x&state=s"
	rec := httptest.NewRecorder()
	SetNext(rec, back)
	for _, c := range rec.Result().Cookies() {
		b.cookies[c.Name] = c.Value
	}
	if b.cookies[nextCookie] == "" {
		t.Fatal("no next cookie")
	}
	if to := b.google(googleClaims{Sub: "g-oauth", Email: "oauth@example.com"}); to != back {
		t.Fatalf("after sign-in: %q", to)
	}
	if _, ok := b.cookies[nextCookie]; ok {
		t.Fatal("next cookie kept after use")
	}
}

func TestSetNextRefusesOtherPaths(t *testing.T) {
	for _, p := range []string{"/", "https://evil.example/oauth/authorize?x", "//evil.example", "/oauth/authorize", "/oauth/authorize?a\r\nb",
		"/oauth/authorize?" + strings.Repeat("a", maxNext)} {
		rec := httptest.NewRecorder()
		SetNext(rec, p)
		if len(rec.Result().Cookies()) != 0 {
			t.Errorf("SetNext(%q) set a cookie", p)
		}
	}
	// A forged cookie pointing elsewhere is ignored.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: nextCookie, Value: base64.RawURLEncoding.EncodeToString([]byte("https://evil.example/"))})
	rec := httptest.NewRecorder()
	(&Service{}).afterSignIn(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/?account=signed-in" {
		t.Fatalf("forged next cookie went to %q", loc)
	}
}
