package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestNormalizeEmail(t *testing.T) {
	ok := map[string]string{
		"Ucup@Example.com":    "ucup@example.com",
		"  a.b+tag@mail.co  ": "a.b+tag@mail.co",
	}
	for in, want := range ok {
		got, valid := normalizeEmail(in)
		if !valid || got != want {
			t.Errorf("normalizeEmail(%q) = %q, %v; want %q", in, got, valid, want)
		}
	}
	for _, in := range []string{"", "nope", "a@b", "Name <a@b.co>", "a@b.co\r\nBcc: x@y.z", "a@b.co, c@d.co", strings.Repeat("a", 250) + "@b.co"} {
		if _, valid := normalizeEmail(in); valid {
			t.Errorf("normalizeEmail(%q) should be invalid", in)
		}
	}
}

func TestTokens(t *testing.T) {
	a, b := newToken(), newToken()
	if a == b || !wellFormed(a) || len(hashToken(a)) != 32 {
		t.Fatal("tokens must be random 256-bit values")
	}
	for _, bad := range []string{"", "short", strings.Repeat("!", 43), a + "x"} {
		if wellFormed(bad) {
			t.Errorf("wellFormed(%q) = true", bad)
		}
	}
}

func TestDeviceName(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36":                       "Chrome on macOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": "Safari on iPhone",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0":                   "Edge on Windows",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                                  "Firefox on Linux",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36":                                "Chrome on Android",
		"curl/8.0": "Browser",
	}
	for ua, want := range cases {
		if got := deviceName(ua); got != want {
			t.Errorf("deviceName(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := FromEnv(env(map[string]string{}), "8080")
	if err != nil || c.PublicURL != "http://localhost:8080" || c.GoogleEnabled() {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c, err = FromEnv(env(map[string]string{"PUBLIC_URL": "https://shazydoc.cloud/", "SMTP_HOST": "smtp.example.com", "SMTP_FROM": "Shazydoc <no-reply@example.com>", "SMTP_TLS": "tls"}), "8080")
	if err != nil || c.PublicURL != "https://shazydoc.cloud" || c.SMTP.Port != "465" || c.origin() != "https://shazydoc.cloud" {
		t.Fatalf("smtp: %+v %v", c, err)
	}
	for _, u := range []string{"http://localhost:8080", "http://app.localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080", "https://localhost"} {
		if _, err := FromEnv(env(map[string]string{"PUBLIC_URL": u}), "8080"); err != nil {
			t.Errorf("%s without SMTP should work: %v", u, err)
		}
	}
	bad := []map[string]string{
		// Sign-in links would end up in the log of a public server.
		{"PUBLIC_URL": "https://shazydoc.cloud"},
		{"PUBLIC_URL": "http://shazydoc.cloud"},
		{"PUBLIC_URL": "https://localhost.example.com"},
		{"PUBLIC_URL": "shazydoc.cloud"},
		{"PUBLIC_URL": "https://x.com/app"},
		{"GOOGLE_CLIENT_ID": "id"},
		{"SMTP_HOST": "smtp.example.com"},
		{"SMTP_HOST": "smtp.example.com", "SMTP_FROM": "a@b.co", "SMTP_TLS": "none"},
	}
	for _, m := range bad {
		if _, err := FromEnv(env(m), "8080"); err == nil {
			t.Errorf("FromEnv(%v) should fail", m)
		}
	}
}

func TestSMTPRejectsHeaderInjection(t *testing.T) {
	err := SMTPMailer{Host: "127.0.0.1", Port: "1", From: "a@b.co"}.Send(context.Background(), Message{To: "x@y.co\r\nBcc: z@w.co", Subject: "s"})
	if err == nil || !strings.Contains(err.Error(), "invalid header") {
		t.Fatalf("got %v", err)
	}
}

func TestBuildMessage(t *testing.T) {
	from, _ := mail.ParseAddress("Shazydoc <no-reply@example.com>")
	b := string(buildMessage(from, Message{To: "u@example.com", Subject: "Sign in", Text: "Hi\nhttps://x/auth/verify?token=abc\n"}))
	for _, want := range []string{"From: \"Shazydoc\" <no-reply@example.com>\r\n", "To: u@example.com\r\n", "Content-Transfer-Encoding: quoted-printable", "token=3Dabc"} {
		if !strings.Contains(b, want) {
			t.Errorf("message missing %q:\n%s", want, b)
		}
	}
}

func idToken(claims map[string]any) string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	return enc(map[string]string{"alg": "RS256"}) + "." + enc(claims) + ".sig"
}

func TestValidateIDToken(t *testing.T) {
	g := newGoogle("client-1", "secret", "https://note.example.com")
	now := time.Unix(1_800_000_000, 0)
	good := func() map[string]any {
		return map[string]any{"iss": "https://accounts.google.com", "aud": "client-1", "exp": now.Unix() + 60,
			"sub": "123", "email": "Ucup@Gmail.com", "email_verified": true, "name": "Ucup", "nonce": "n1"}
	}
	id, err := g.validateIDToken(idToken(good()), "n1", now)
	if err != nil || id.Email != "ucup@gmail.com" || id.Sub != "123" {
		t.Fatalf("good token: %+v %v", id, err)
	}
	mutations := map[string]func(m map[string]any){
		"iss":      func(m map[string]any) { m["iss"] = "https://evil.example.com" },
		"aud":      func(m map[string]any) { m["aud"] = "other-client" },
		"exp":      func(m map[string]any) { m["exp"] = now.Unix() - 1 },
		"nonce":    func(m map[string]any) { m["nonce"] = "n2" },
		"verified": func(m map[string]any) { m["email_verified"] = false },
		"sub":      func(m map[string]any) { m["sub"] = "" },
	}
	for name, mut := range mutations {
		c := good()
		mut(c)
		if _, err := g.validateIDToken(idToken(c), "n1", now); err == nil {
			t.Errorf("%s: should be rejected", name)
		}
	}
	if _, err := g.validateIDToken("not-a-jwt", "n1", now); err == nil {
		t.Error("malformed token should be rejected")
	}
}

func TestOriginAndIP(t *testing.T) {
	s := &Service{cfg: Config{PublicURL: "https://note.example.com"}}
	r := httptest.NewRequest("POST", "/api/auth/logout", nil)
	if s.sameOrigin(r) {
		t.Error("no Origin and no Sec-Fetch-Site should be refused")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if !s.sameOrigin(r) {
		t.Error("Sec-Fetch-Site same-origin should pass")
	}
	r.Header.Set("Origin", "https://evil.example.com")
	if s.sameOrigin(r) {
		t.Error("foreign Origin should be refused")
	}
	r.Header.Set("Origin", "https://note.example.com")
	if !s.sameOrigin(r) {
		t.Error("own Origin should pass")
	}
	// Referrer-Policy: no-referrer makes browsers send "Origin: null" on
	// same-origin form posts; Sec-Fetch-Site decides then.
	r.Header.Set("Origin", "null")
	if !s.sameOrigin(r) {
		t.Error("Origin null with Sec-Fetch-Site same-origin should pass")
	}
	for _, site := range []string{"cross-site", "same-site", "none", ""} {
		r.Header.Set("Sec-Fetch-Site", site)
		if s.sameOrigin(r) {
			t.Errorf("Origin null with Sec-Fetch-Site %q should be refused", site)
		}
	}

	r.RemoteAddr = "10.0.0.2:5555"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.7")
	if ip := s.clientIP(r); ip != "10.0.0.2" {
		t.Errorf("without TRUST_PROXY: %s", ip)
	}
	s.cfg.TrustProxy = true
	if ip := s.clientIP(r); ip != "203.0.113.7" {
		t.Errorf("with TRUST_PROXY: %s", ip)
	}
}

func TestDisabled(t *testing.T) {
	h := Disabled("mailto:admin@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/config", nil))
	body, _ := io.ReadAll(rec.Body)
	if rec.Code != 200 || !strings.Contains(string(body), `"accounts":false`) || !strings.Contains(string(body), `"admin_contact":"mailto:admin@example.com"`) {
		t.Fatalf("config: %d %s", rec.Code, body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/magic-link", nil))
	if rec.Code != 404 {
		t.Fatalf("other routes: %d", rec.Code)
	}
}

func TestLogMailerLogsLinksOnTheirOwn(t *testing.T) {
	var buf bytes.Buffer
	m := LogMailer{Log: slog.New(slog.NewJSONHandler(&buf, nil))} // same handler as main
	link := "http://localhost:8080/auth/verify?token=" + strings.Repeat("a", 43)
	err := m.Send(context.Background(), Message{To: "a@example.com", Subject: "Sign in", Text: "Hi,\n\nUse this link.\n\n" + link + "\n\nIgnore otherwise.\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"link":"`+link+`"`) {
		t.Fatalf("no clean link attribute in log:\n%s", buf.String())
	}
	if got := links("see https://a.example and\n  https://b.example/x  \nhttp://c.example\n\"https://d.example\""); len(got) != 2 || got[0] != "https://b.example/x" || got[1] != "http://c.example" {
		t.Fatalf("links = %q", got)
	}
}

func TestContactURL(t *testing.T) {
	for v, ok := range map[string]bool{
		"": true, "https://wa.me/628123": true, "mailto:admin@example.com": true,
		"http://example.com": false, "javascript:alert(1)": false, "mailto:": false, "https://": false,
	} {
		if _, err := ContactURL(v); (err == nil) != ok {
			t.Errorf("ContactURL(%q) err=%v", v, err)
		}
	}
}
