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
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/db"
)

// These tests need a real PostgreSQL. Set TEST_DATABASE_URL to a database
// they may wipe, e.g. postgres://postgres:postgres@localhost:5432/shazydoc_test.

type captureMailer struct{ sent chan Message }

func (c captureMailer) Send(_ context.Context, m Message) error { c.sent <- m; return nil }

type env struct {
	t      *testing.T
	pool   *pgxpool.Pool
	svc    *Service
	srv    *httptest.Server
	mail   captureMailer
	google *httptest.Server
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
	e := &env{t: t, pool: pool, mail: captureMailer{sent: make(chan Message, 20)}}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.svc.ServeHTTP(w, r) }))
	t.Cleanup(e.srv.Close)
	cfg := Config{PublicURL: e.srv.URL, GoogleClientID: "client-1", GoogleClientSecret: "secret-1"}
	e.svc = New(cfg, pool, e.mail, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return e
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

func (b *browser) requestLink(email string) *http.Response {
	return b.do(http.MethodPost, "/api/auth/magic-link", strings.NewReader(`{"email":"`+email+`"}`), map[string]string{"Content-Type": "application/json"})
}

var linkRe = regexp.MustCompile(`/auth/verify\?token=([A-Za-z0-9_-]{43})`)

func (e *env) nextLink() string {
	e.t.Helper()
	select {
	case m := <-e.mail.sent:
		match := linkRe.FindStringSubmatch(m.Text)
		if match == nil {
			e.t.Fatalf("no link in email: %q", m.Text)
		}
		return match[1]
	case <-time.After(3 * time.Second):
		e.t.Fatal("no email sent")
	}
	return ""
}

func (e *env) noMail() {
	select {
	case m := <-e.mail.sent:
		e.t.Fatalf("unexpected email to %s", m.To)
	case <-time.After(200 * time.Millisecond):
	}
}

func (b *browser) confirm(token string) *http.Response {
	return b.do(http.MethodPost, "/auth/verify", strings.NewReader("token="+token), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func (b *browser) signIn(email string) {
	b.e.t.Helper()
	if resp := b.requestLink(email); resp.StatusCode != http.StatusAccepted {
		b.e.t.Fatalf("request link: %d %s", resp.StatusCode, readBody(resp))
	}
	resp := b.confirm(b.e.nextLink())
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/?account=signed-in" {
		b.e.t.Fatalf("confirm: %d %s", resp.StatusCode, readBody(resp))
	}
	b.me()
}

// signInDirect skips the email (and its per-address limit) by creating the
// link in the database.
func (b *browser) signInDirect(email string) {
	b.e.t.Helper()
	tok := newToken()
	if err := b.e.svc.store.CreateMagicLink(context.Background(), email, hashToken(tok), time.Now().Add(time.Minute)); err != nil {
		b.e.t.Fatal(err)
	}
	b.signInWith(tok)
}

const (
	uaMac     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	uaIPhone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"
	uaWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0"
	uaLinux   = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
)

func TestMagicLinkFlow(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)

	if m := b.me(); m.User != nil {
		t.Fatal("should start signed out")
	}
	if resp := b.requestLink("Ucup@Example.com"); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("request: %d", resp.StatusCode)
	}
	tok := e.nextLink()

	// The emailed link opens a confirm page and does not use the token up.
	for i := 0; i < 2; i++ {
		resp := b.do(http.MethodGet, "/auth/verify?token="+tok, nil, nil)
		body := readBody(resp)
		if resp.StatusCode != 200 || !strings.Contains(body, `action="/auth/verify"`) || !strings.Contains(body, "Chrome on macOS") {
			t.Fatalf("confirm page: %d %s", resp.StatusCode, body)
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "form-action 'self'") {
			t.Fatal("confirm page needs its own CSP")
		}
	}
	resp := b.confirm(tok)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm: %d %s", resp.StatusCode, readBody(resp))
	}
	sc := resp.Header.Get("Set-Cookie")
	for _, want := range []string{"__Host-sd_session=", "HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie missing %q: %s", want, sc)
		}
	}
	m := b.me()
	if m.User == nil || m.User.Email != "ucup@example.com" || m.Pending || len(m.Devices) != 1 || m.Devices[0].Name != "Chrome on macOS" || m.Devices[0].ID != m.DeviceID {
		t.Fatalf("me: %+v", m)
	}

	// Single use.
	other := e.browser(uaLinux)
	if resp := other.confirm(tok); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("reused token: %d", resp.StatusCode)
	}
	if resp := other.do(http.MethodGet, "/auth/verify?token="+tok, nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("used link page: %d", resp.StatusCode)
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

func TestExpiredLink(t *testing.T) {
	e := setup(t)
	tok := newToken()
	if err := e.svc.store.CreateMagicLink(context.Background(), "a@example.com", hashToken(tok), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if resp := e.browser(uaMac).confirm(tok); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expired link: %d", resp.StatusCode)
	}
	if err := e.svc.store.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestMagicLinkRequestLimits(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	// Per email: 3 links per 15 minutes, then quietly nothing (same answer).
	for i := 0; i < 4; i++ {
		resp := b.requestLink("limit@example.com")
		if body := readBody(resp); resp.StatusCode != http.StatusAccepted || !strings.Contains(body, `"ok":true`) {
			t.Fatalf("request %d: %d %s", i, resp.StatusCode, body)
		}
		if i < 3 {
			e.nextLink()
		}
	}
	e.noMail()
	// Per IP: 10 requests per 15 minutes.
	for i := 0; i < 6; i++ {
		b.requestLink("other" + string(rune('a'+i)) + "@example.com")
	}
	if resp := b.requestLink("one-more@example.com"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("IP limit: %d", resp.StatusCode)
	}
	// Bad input.
	if resp := e.browser(uaLinux).requestLink("not-an-email"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad email: %d", resp.StatusCode)
	}
}

func TestCSRF(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	if resp := b.requestLink("x@example.com"); resp.StatusCode != http.StatusAccepted {
		t.Fatal(resp.StatusCode)
	}
	b.signInWith(e.nextLink())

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
	if resp := b.do(http.MethodPost, "/api/auth/magic-link", strings.NewReader(`{"email":"y@example.com"}`), map[string]string{"Origin": "https://evil.example.com"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site link request: %d", resp.StatusCode)
	}
}

// A real browser posts the confirm form with "Origin: null" because every
// response sets Referrer-Policy: no-referrer.
func TestConfirmWithNullOrigin(t *testing.T) {
	e := setup(t)
	b := e.browser(uaMac)
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "null"}

	if resp := b.requestLink("n@example.com"); resp.StatusCode != http.StatusAccepted {
		t.Fatal(resp.StatusCode)
	}
	tok := e.nextLink()
	form["Sec-Fetch-Site"] = "cross-site"
	if resp := b.do(http.MethodPost, "/auth/verify", strings.NewReader("token="+tok), form); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("null origin, cross-site: %d", resp.StatusCode)
	}
	form["Sec-Fetch-Site"] = "same-origin"
	resp := b.do(http.MethodPost, "/auth/verify", strings.NewReader("token="+tok), form)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/?account=signed-in" {
		t.Fatalf("null origin, same-origin: %d %s", resp.StatusCode, readBody(resp))
	}
	if m := b.me(); m.User == nil {
		t.Fatal("not signed in")
	}
}

func (b *browser) signInWith(token string) {
	b.e.t.Helper()
	if resp := b.confirm(token); resp.StatusCode != http.StatusSeeOther {
		b.e.t.Fatalf("confirm: %d", resp.StatusCode)
	}
	b.me()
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
	mac.signInDirect(email)
	phone.signInDirect(email)
	win.signInDirect(email)

	// 4th device: signed in but pending, can only manage devices.
	linux.signInDirect(email)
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
	stranger.signInDirect("stranger@example.com")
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
	mac.signInDirect("free@example.com")
	if m := mac.me(); m.Pending || m.MaxDevices != 1 {
		t.Fatalf("first device: %+v", m)
	}
	phone.signInDirect("free@example.com")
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
	var nonce, challenge string
	sub := "google-sub-1"
	e.google = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("code") != "good-code" || r.PostForm.Get("client_secret") != "secret-1" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idToken(map[string]any{
			"iss": "https://accounts.google.com", "aud": "client-1", "exp": time.Now().Unix() + 300,
			"sub": sub, "email": "Linked@Example.com", "email_verified": true, "name": "Linked User", "nonce": nonce,
		})})
	}))
	t.Cleanup(e.google.Close)
	e.svc.google.tokenURL = e.google.URL

	// An account that already exists from a magic link gets linked.
	e.browser(uaMac).signIn("linked@example.com")

	b := e.browser(uaWindows)
	if body := readBody(b.do(http.MethodGet, "/api/config", nil, nil)); !strings.Contains(body, `"google":true`) {
		t.Fatalf("config: %s", body)
	}
	start := func() url.Values {
		resp := b.do(http.MethodGet, "/auth/google/start", nil, nil)
		loc, _ := url.Parse(resp.Header.Get("Location"))
		q := loc.Query()
		if resp.StatusCode != http.StatusFound || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("redirect_uri") != e.srv.URL+"/auth/google/callback" {
			t.Fatalf("start: %d %s", resp.StatusCode, loc)
		}
		nonce, challenge = q.Get("nonce"), q.Get("code_challenge")
		return q
	}

	// Wrong state is refused, and the attempt cookie is gone afterwards.
	start()
	resp := b.do(http.MethodGet, "/auth/google/callback?code=good-code&state=wrong", nil, nil)
	if resp.Header.Get("Location") != "/?account=error" || b.me().User != nil {
		t.Fatalf("wrong state: %s", resp.Header.Get("Location"))
	}

	q := start()
	resp = b.do(http.MethodGet, "/auth/google/callback?code=good-code&state="+q.Get("state"), nil, nil)
	if resp.Header.Get("Location") != "/?account=signed-in" {
		t.Fatalf("callback: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	m := b.me()
	if m.User == nil || m.User.Email != "linked@example.com" || len(m.Devices) != 2 {
		t.Fatalf("me after google: %+v", m)
	}

	// Replaying the callback (cookie already used) fails.
	resp = b.do(http.MethodGet, "/auth/google/callback?code=good-code&state="+q.Get("state"), nil, nil)
	if resp.Header.Get("Location") != "/?account=error" {
		t.Fatalf("replayed callback: %s", resp.Header.Get("Location"))
	}

	// User cancelled at Google.
	q = start()
	resp = e.browser(uaLinux).do(http.MethodGet, "/auth/google/callback?error=access_denied&state="+q.Get("state"), nil, nil)
	if resp.Header.Get("Location") != "/?account=error" {
		t.Fatalf("cancel without the attempt cookie: %s", resp.Header.Get("Location"))
	}
	resp = b.do(http.MethodGet, "/auth/google/callback?error=access_denied&state="+q.Get("state"), nil, nil)
	if resp.Header.Get("Location") != "/?account=cancelled" {
		t.Fatalf("cancel: %s", resp.Header.Get("Location"))
	}

	// The same email with a different Google account is refused.
	sub = "google-sub-2"
	c := e.browser(uaIPhone)
	b = c
	q = start()
	resp = c.do(http.MethodGet, "/auth/google/callback?code=good-code&state="+q.Get("state"), nil, nil)
	if resp.Header.Get("Location") != "/?account=google-conflict" {
		t.Fatalf("conflict: %s", resp.Header.Get("Location"))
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
	mac.signInDirect(email)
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
		e.browser(ua).signInDirect(email)
	}
	linux := e.browser(uaLinux)
	linux.signInDirect(email)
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
	tok := newToken()
	if err := b.e.svc.store.CreateMagicLink(context.Background(), "oauth@example.com", hashToken(tok), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	resp := b.confirm(tok)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != back {
		t.Fatalf("after sign-in: %d %q", resp.StatusCode, resp.Header.Get("Location"))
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
