package auth

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

const (
	sessionCookie  = "__Host-sd_session"
	oauthCookie    = "__Host-sd_oauth"
	sessionTTL     = 30 * 24 * time.Hour
	pendingTTL     = 15 * time.Minute
	magicLinkTTL   = 15 * time.Minute
	emailLinkLimit = 3 // links per email per magicLinkTTL
)

// Service serves the account API (/api/...) and sign-in pages (/auth/...).
type Service struct {
	cfg    Config
	store  *Store
	mailer Mailer
	google *google
	log    *slog.Logger
	mux    *http.ServeMux

	linkIP   *ratelimit.Limiter // magic link requests per IP
	verifyIP *ratelimit.Limiter // link confirmations and Google callbacks per IP
	now      func() time.Time

	// deviceLimit is how many devices a user may sign in on (the plan's
	// quota); nil means MaxDevices.
	deviceLimit func(ctx context.Context, userID, email string) (int, error)
}

// SetDeviceLimit sets how many devices each user may sign in on, at most
// MaxDevices. Set it before serving.
func (s *Service) SetDeviceLimit(fn func(ctx context.Context, userID, email string) (int, error)) {
	s.deviceLimit = fn
}

func (s *Service) maxDevices(ctx context.Context, userID, email string) (int, error) {
	if s.deviceLimit == nil {
		return MaxDevices, nil
	}
	n, err := s.deviceLimit(ctx, userID, email)
	if err != nil {
		return 0, err
	}
	return max(1, min(n, MaxDevices)), nil
}

func devicesText(n int) string {
	if n == 1 {
		return "Your plan includes 1 signed-in device. Sign out of the other one first."
	}
	return fmt.Sprintf("You're signed in on %d devices. Sign out of one first.", n)
}

// New builds the service. mailer may be nil: then SMTP is used when
// configured, otherwise links are only logged (dev mode: FromEnv allows that
// on localhost only).
func New(cfg Config, pool *pgxpool.Pool, mailer Mailer, log *slog.Logger) *Service {
	if mailer == nil {
		if cfg.SMTP.Host != "" {
			mailer = cfg.SMTP
		} else {
			mailer = LogMailer{Log: log}
		}
	}
	s := &Service{
		cfg:      cfg,
		store:    NewStore(pool),
		mailer:   mailer,
		log:      log,
		mux:      http.NewServeMux(),
		linkIP:   ratelimit.New(10, 15*time.Minute),
		verifyIP: ratelimit.New(30, 15*time.Minute),
		now:      time.Now,
	}
	if cfg.GoogleEnabled() {
		s.google = newGoogle(cfg.GoogleClientID, cfg.GoogleClientSecret, cfg.PublicURL)
	}
	m := s.mux
	m.HandleFunc("GET /api/config", s.handleConfig)
	m.HandleFunc("POST /api/auth/magic-link", s.mutation(s.handleMagicLink))
	m.HandleFunc("GET /auth/verify", s.handleVerifyPage)
	m.HandleFunc("POST /auth/verify", s.mutation(s.handleVerify))
	m.HandleFunc("GET /auth/google/start", s.handleGoogleStart)
	m.HandleFunc("GET /auth/google/callback", s.handleGoogleCallback)
	m.HandleFunc("GET /api/me", s.handleMe)
	m.HandleFunc("POST /api/auth/logout", s.mutation(s.withSession(true, s.handleLogout)))
	m.HandleFunc("POST /api/devices/activate", s.mutation(s.withSession(true, s.handleActivate)))
	m.HandleFunc("DELETE /api/devices/{id}", s.mutation(s.withSession(true, s.handleRevoke)))
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
	return s
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// RunCleanup deletes expired links and sessions every hour until ctx ends.
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.store.Cleanup(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("auth cleanup", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Disabled answers when no database is configured: the app runs in local
// mode only.
func Disabled(adminContact string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/config" && r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"accounts": false, "google": false, "admin_contact": adminContact})
			return
		}
		jsonError(w, http.StatusNotFound, "accounts are not enabled on this server")
	})
}

// SendMail sends an email through the configured mailer (SMTP, or the log
// in dev mode). Other packages use it for notices such as workspace invites.
func (s *Service) SendMail(ctx context.Context, to, subject, text string) error {
	return s.mailer.Send(ctx, Message{To: to, Subject: subject, Text: text})
}

// ClientIP is the caller's address, read from X-Forwarded-For only when
// TRUST_PROXY is on.
func (s *Service) ClientIP(r *http.Request) string { return s.clientIP(r) }

func (s *Service) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		// Traefik appends the address it saw, so the last entry is the one
		// the client can't forge.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// sameOrigin is the first CSRF layer for every mutation: the browser's
// Origin header (or Sec-Fetch-Site) must say the request came from this site.
func (s *Service) sameOrigin(r *http.Request) bool {
	// Browsers send "Origin: null" instead of the real origin when the
	// referrer policy is no-referrer, which every response here sets. Treat
	// it like a missing Origin and fall back to Sec-Fetch-Site.
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		return o == s.cfg.origin()
	}
	return r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

func (s *Service) mutation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.sameOrigin(r) {
			jsonError(w, http.StatusForbidden, "cross-site request blocked")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		next(w, r)
	}
}

// ClearSession removes the session cookie (after the account is deleted).
func ClearSession(w http.ResponseWriter) { setCookie(w, sessionCookie, "", -1) }

func setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   true, // __Host- prefix requires it; browsers treat localhost as secure
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(maxAge.Seconds()),
	}
	if maxAge < 0 {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func sessionToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || !wellFormed(c.Value) {
		return "", false
	}
	return c.Value, true
}

func (s *Service) currentSession(r *http.Request) (Session, []byte, bool, error) {
	tok, ok := sessionToken(r)
	if !ok {
		return Session{}, nil, false, nil
	}
	hash := hashToken(tok)
	sess, ok, err := s.store.SessionByToken(r.Context(), hash)
	return sess, hash, ok, err
}

type sessionHandler func(w http.ResponseWriter, r *http.Request, sess Session, hash []byte)

// withSession requires a live session, and with csrf the X-CSRF-Token header
// matching that session (second CSRF layer, synchronizer token).
func (s *Service) withSession(csrf bool, next sessionHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, hash, ok, err := s.currentSession(r)
		if err != nil {
			s.log.Error("load session", "err", err)
			jsonError(w, http.StatusInternalServerError, "something went wrong")
			return
		}
		if !ok {
			setCookie(w, sessionCookie, "", -1)
			jsonError(w, http.StatusUnauthorized, "not signed in")
			return
		}
		if csrf && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(sess.CSRF)) != 1 {
			jsonError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		next(w, r, sess, hash)
	}
}

// Identify lets other API packages (cloud sync) use the session. It answers
// the request itself and returns false when the caller isn't signed in, is
// waiting for a device slot, or (for a mutation) fails the Origin or CSRF
// check.
func (s *Service) Identify(w http.ResponseWriter, r *http.Request, mutation bool) (User, bool) {
	if mutation && !s.sameOrigin(r) {
		jsonError(w, http.StatusForbidden, "cross-site request blocked")
		return User{}, false
	}
	var u User
	ok := false
	s.withSession(mutation, func(w http.ResponseWriter, r *http.Request, sess Session, _ []byte) {
		if sess.Pending() {
			jsonError(w, http.StatusForbidden, "You're at the device limit. Remove a device first.")
			return
		}
		u, ok = sess.User, true
	})(w, r)
	return u, ok
}

// CurrentSession returns the request's live session, for server-rendered
// pages in other packages (the OAuth consent page).
func (s *Service) CurrentSession(r *http.Request) (Session, bool, error) {
	sess, _, ok, err := s.currentSession(r)
	return sess, ok, err
}

// nextCookie holds where to go after signing in, when a sign-in started
// from a page that wants the browser back (the OAuth consent page). Only
// /oauth/authorize is allowed, so it can't become an open redirect.
const (
	nextCookie = "__Host-sd_next"
	nextPrefix = "/oauth/authorize?"
	maxNext    = 3000
)

func validNext(p string) bool {
	return strings.HasPrefix(p, nextPrefix) && len(p) <= maxNext && !strings.ContainsAny(p, "\r\n\\")
}

// SetNext asks for the browser to come back to path after the next sign-in
// (within 15 minutes). It does nothing for a path it doesn't allow.
func SetNext(w http.ResponseWriter, path string) {
	if !validNext(path) {
		return
	}
	setCookie(w, nextCookie, base64.RawURLEncoding.EncodeToString([]byte(path)), 15*time.Minute)
}

// afterSignIn sends the browser on after a successful sign-in: back to the
// page that asked (SetNext), or to the app.
func (s *Service) afterSignIn(w http.ResponseWriter, r *http.Request) {
	dest := "/?account=signed-in"
	if c, err := r.Cookie(nextCookie); err == nil {
		setCookie(w, nextCookie, "", -1)
		if b, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil && validNext(string(b)) {
			dest = string(b)
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// signIn starts a new session for user. Any session this browser already
// had is revoked first (session rotation on sign-in).
func (s *Service) signIn(w http.ResponseWriter, r *http.Request, u User) (pending bool, err error) {
	if old, ok := sessionToken(r); ok {
		if err := s.store.RevokeSession(r.Context(), hashToken(old)); err != nil {
			return false, err
		}
	}
	tok := newToken()
	now := s.now()
	limit, err := s.maxDevices(r.Context(), u.ID, u.Email)
	if err != nil {
		return false, err
	}
	pending, err = s.store.CreateSession(r.Context(), u.ID, deviceName(r.UserAgent()), limit, hashToken(tok), newToken(),
		now.Add(sessionTTL), now.Add(pendingTTL))
	if err != nil {
		return false, err
	}
	ttl := sessionTTL
	if pending {
		ttl = pendingTTL
	}
	setCookie(w, sessionCookie, tok, ttl)
	return pending, nil
}

// ---------- handlers ----------

func (s *Service) handleConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": true, "google": s.google != nil, "admin_contact": s.cfg.AdminContact})
}

// handleMagicLink always answers the same way for valid input, whether or not
// an account exists, so it can't be used to find out who has an account.
func (s *Service) handleMagicLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return
	}
	email, ok := normalizeEmail(in.Email)
	if !ok {
		jsonError(w, http.StatusBadRequest, "Enter a valid email address.")
		return
	}
	if !s.linkIP.Allow(s.clientIP(r)) {
		jsonError(w, http.StatusTooManyRequests, "Too many sign-in requests. Try again in a few minutes.")
		return
	}
	sent := map[string]bool{"ok": true}
	ctx := r.Context()
	n, err := s.store.RecentMagicLinks(ctx, email, s.now().Add(-magicLinkTTL))
	if err != nil {
		s.log.Error("count magic links", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	if n >= emailLinkLimit {
		// Quietly skip: the answer must not differ by address.
		writeJSON(w, http.StatusAccepted, sent)
		return
	}
	tok := newToken()
	if err := s.store.CreateMagicLink(ctx, email, hashToken(tok), s.now().Add(magicLinkTTL)); err != nil {
		s.log.Error("create magic link", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	msg := Message{
		To:      email,
		Subject: "Sign in to Shazydoc",
		Text: "Hi,\n\nUse this link to sign in to Shazydoc. It works once and expires in 15 minutes.\n\n" +
			s.cfg.PublicURL + "/auth/verify?token=" + tok + "\n\n" +
			"If you didn't ask for this, you can ignore this email. Nobody can sign in without the link.\n",
	}
	// Send in the background so the response time doesn't depend on the
	// mail server.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.mailer.Send(ctx, msg); err != nil {
			s.log.Error("send magic link", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, sent)
}

func (s *Service) handleVerifyPage(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	if !wellFormed(tok) {
		linkExpiredPage(w)
		return
	}
	ok, err := s.store.MagicLinkValid(r.Context(), hashToken(tok))
	if err != nil {
		s.log.Error("check magic link", "err", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	if !ok {
		linkExpiredPage(w)
		return
	}
	renderPage(w, http.StatusOK, page{
		Title: "Sign in to Shazydoc",
		Text:  "You're signing in on " + deviceName(r.UserAgent()) + ". Your local notes stay in this browser.",
		Token: tok,
	})
}

func (s *Service) handleVerify(w http.ResponseWriter, r *http.Request) {
	if !s.verifyIP.Allow(s.clientIP(r)) {
		renderPage(w, http.StatusTooManyRequests, page{Title: "Too many attempts", Text: "Wait a few minutes and try the link again."})
		return
	}
	tok := r.PostFormValue("token")
	if !wellFormed(tok) {
		linkExpiredPage(w)
		return
	}
	email, ok, err := s.store.ConsumeMagicLink(r.Context(), hashToken(tok))
	if err != nil {
		s.log.Error("consume magic link", "err", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	if !ok {
		linkExpiredPage(w)
		return
	}
	u, err := s.store.UserByEmail(r.Context(), email)
	if err == nil {
		_, err = s.signIn(w, r, u)
	}
	if err != nil {
		s.log.Error("magic link sign-in", "err", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	s.afterSignIn(w, r)
}

func (s *Service) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	if s.google == nil {
		http.NotFound(w, r)
		return
	}
	a := newAttempt()
	setCookie(w, oauthCookie, a.cookieValue(), 10*time.Minute)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.google.authCodeURL(a), http.StatusFound)
}

func (s *Service) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	if s.google == nil {
		http.NotFound(w, r)
		return
	}
	fail := func(reason string, err error) {
		if err != nil {
			s.log.Warn("google sign-in failed", "reason", reason, "err", err)
		}
		http.Redirect(w, r, "/?account="+reason, http.StatusSeeOther)
	}
	if !s.verifyIP.Allow(s.clientIP(r)) {
		fail("error", errors.New("rate limited"))
		return
	}
	c, err := r.Cookie(oauthCookie)
	setCookie(w, oauthCookie, "", -1) // one attempt per cookie
	if err != nil {
		fail("error", errors.New("missing oauth cookie"))
		return
	}
	a, ok := parseAttempt(c.Value)
	q := r.URL.Query()
	if !ok || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(a.State)) != 1 {
		fail("error", errors.New("state mismatch"))
		return
	}
	if q.Get("error") != "" {
		fail("cancelled", nil)
		return
	}
	code := q.Get("code")
	if code == "" || len(code) > 2048 {
		fail("error", errors.New("missing code"))
		return
	}
	id, err := s.google.exchange(r.Context(), code, a, s.now())
	if err != nil {
		fail("error", err)
		return
	}
	u, err := s.store.UserForGoogle(r.Context(), id.Sub, id.Email, id.Name)
	if errors.Is(err, ErrGoogleConflict) {
		fail("google-conflict", err)
		return
	}
	if err == nil {
		_, err = s.signIn(w, r, u)
	}
	if err != nil {
		fail("error", err)
		return
	}
	s.afterSignIn(w, r)
}

type meResponse struct {
	User       *meUser  `json:"user"`
	Pending    bool     `json:"pending,omitempty"`
	DeviceID   string   `json:"device_id,omitempty"`
	CSRFToken  string   `json:"csrf_token,omitempty"`
	MaxDevices int      `json:"max_devices,omitempty"`
	Devices    []Device `json:"devices,omitempty"`
}

type meUser struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// handleMe answers 200 with user=null when signed out, so the app can check
// on every load without errors in the console.
func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, _, ok, err := s.currentSession(r)
	if err != nil {
		s.log.Error("load session", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	if !ok {
		if _, had := sessionToken(r); had {
			setCookie(w, sessionCookie, "", -1)
		}
		writeJSON(w, http.StatusOK, meResponse{})
		return
	}
	if !sess.Pending() {
		if err := s.store.TouchDevice(r.Context(), sess.DeviceID); err != nil {
			s.log.Error("touch device", "err", err)
		}
	}
	devices, err := s.store.ListDevices(r.Context(), sess.ID)
	if err != nil {
		s.log.Error("list devices", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	if devices == nil {
		devices = []Device{}
	}
	limit, err := s.maxDevices(r.Context(), sess.ID, sess.Email)
	if err != nil {
		s.log.Error("device limit", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	writeJSON(w, http.StatusOK, meResponse{
		User:       &meUser{Email: sess.Email, Name: sess.Name},
		Pending:    sess.Pending(),
		DeviceID:   sess.DeviceID,
		CSRFToken:  sess.CSRF,
		MaxDevices: limit,
		Devices:    devices,
	})
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request, _ Session, hash []byte) {
	if err := s.store.RevokeSession(r.Context(), hash); err != nil {
		s.log.Error("sign out", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	setCookie(w, sessionCookie, "", -1)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) handleActivate(w http.ResponseWriter, r *http.Request, sess Session, hash []byte) {
	if !sess.Pending() {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	limit, err := s.maxDevices(r.Context(), sess.ID, sess.Email)
	if err != nil {
		s.log.Error("device limit", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	ok, err := s.store.ActivatePending(r.Context(), hash, sess.ID, deviceName(r.UserAgent()), limit, s.now().Add(sessionTTL))
	if err != nil {
		s.log.Error("activate session", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	if !ok {
		jsonError(w, http.StatusConflict, devicesText(limit))
		return
	}
	tok, _ := sessionToken(r)
	setCookie(w, sessionCookie, tok, sessionTTL)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request, sess Session, _ []byte) {
	id := r.PathValue("id")
	if !isUUID(id) {
		jsonError(w, http.StatusNotFound, "device not found")
		return
	}
	ok, err := s.store.RevokeDevice(r.Context(), sess.ID, id)
	if err != nil {
		s.log.Error("revoke device", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	if !ok {
		jsonError(w, http.StatusNotFound, "device not found")
		return
	}
	if id == sess.DeviceID {
		setCookie(w, sessionCookie, "", -1)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !('0' <= c && c <= '9' || 'a' <= c && c <= 'f'):
			return false
		}
	}
	return true
}
