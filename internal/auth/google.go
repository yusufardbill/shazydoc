package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// google implements "Sign in with Google" (OpenID Connect authorization code
// flow with state, PKCE S256 and a nonce).
type google struct {
	clientID     string
	clientSecret string
	redirectURL  string
	authURL      string
	tokenURL     string
	http         *http.Client
}

func newGoogle(clientID, clientSecret, publicURL string) *google {
	return &google{
		clientID:     clientID,
		clientSecret: clientSecret,
		redirectURL:  publicURL + "/auth/google/callback",
		authURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		tokenURL:     "https://oauth2.googleapis.com/token",
		http:         &http.Client{Timeout: 10 * time.Second},
	}
}

// oauthAttempt is kept in a short-lived HttpOnly cookie between the redirect
// to Google and the callback. All three values are random per attempt.
type oauthAttempt struct {
	State    string
	Verifier string
	Nonce    string
}

func newAttempt() oauthAttempt {
	return oauthAttempt{State: newToken(), Verifier: newToken(), Nonce: newToken()}
}

func (a oauthAttempt) cookieValue() string { return a.State + "." + a.Verifier + "." + a.Nonce }

func parseAttempt(v string) (oauthAttempt, bool) {
	p := strings.Split(v, ".")
	if len(p) != 3 || !wellFormed(p[0]) || !wellFormed(p[1]) || !wellFormed(p[2]) {
		return oauthAttempt{}, false
	}
	return oauthAttempt{State: p[0], Verifier: p[1], Nonce: p[2]}, true
}

func (g *google) authCodeURL(a oauthAttempt) string {
	sum := sha256.Sum256([]byte(a.Verifier))
	q := url.Values{
		"client_id":             {g.clientID},
		"redirect_uri":          {g.redirectURL},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {a.State},
		"nonce":                 {a.Nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	return g.authURL + "?" + q.Encode()
}

type googleIdentity struct {
	Sub   string
	Email string
	Name  string
}

// exchange trades the code for tokens and validates the id_token claims.
//
// The id_token comes straight from Google's token endpoint over TLS, in a
// request authenticated with the client secret, so its signature isn't
// checked again here (Google's OpenID Connect docs allow this). The claims
// (iss, aud, exp, nonce, email_verified) are always checked.
func (g *google) exchange(ctx context.Context, code string, a oauthAttempt, now time.Time) (googleIdentity, error) {
	form := url.Values{
		"code":          {code},
		"client_id":     {g.clientID},
		"client_secret": {g.clientSecret},
		"redirect_uri":  {g.redirectURL},
		"grant_type":    {"authorization_code"},
		"code_verifier": {a.Verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return googleIdentity{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.http.Do(req)
	if err != nil {
		return googleIdentity{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return googleIdentity{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return googleIdentity{}, fmt.Errorf("token endpoint: %s", resp.Status)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return googleIdentity{}, err
	}
	return g.validateIDToken(tok.IDToken, a.Nonce, now)
}

func (g *google) validateIDToken(idToken, nonce string, now time.Time) (googleIdentity, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return googleIdentity{}, errors.New("malformed id_token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return googleIdentity{}, errors.New("malformed id_token payload")
	}
	var c struct {
		Iss           string `json:"iss"`
		Aud           string `json:"aud"`
		Exp           int64  `json:"exp"`
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		Nonce         string `json:"nonce"`
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return googleIdentity{}, errors.New("malformed id_token claims")
	}
	switch {
	case c.Iss != "https://accounts.google.com" && c.Iss != "accounts.google.com":
		return googleIdentity{}, errors.New("id_token: wrong iss")
	case c.Aud != g.clientID:
		return googleIdentity{}, errors.New("id_token: wrong aud")
	case now.Unix() >= c.Exp:
		return googleIdentity{}, errors.New("id_token: expired")
	case subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1:
		return googleIdentity{}, errors.New("id_token: wrong nonce")
	case c.Sub == "":
		return googleIdentity{}, errors.New("id_token: no sub")
	case !c.EmailVerified:
		return googleIdentity{}, errors.New("id_token: email not verified")
	}
	email, ok := normalizeEmail(c.Email)
	if !ok {
		return googleIdentity{}, errors.New("id_token: bad email")
	}
	name := c.Name
	if len(name) > 100 {
		name = name[:100]
	}
	return googleIdentity{Sub: c.Sub, Email: email, Name: name}, nil
}
