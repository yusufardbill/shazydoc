//go:build devlogin

package auth

import (
	"context"
	"html/template"
	"net"
	"net/http"
)

// Local sign-in for development: type an address, no Google needed. It can't
// run on a public server, for three separate reasons:
//
//   - the code is only in binaries built with -tags devlogin, and the
//     Dockerfile builds without it;
//   - such a binary refuses to start unless PUBLIC_URL is localhost (FromEnv);
//   - it only answers requests from this machine that no proxy passed on.
const devLoginBuild = true

var devLoginPage = template.Must(template.New("dev").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Local sign-in — Shazydoc</title>
<link rel="stylesheet" href="/styles/tokens.css">
<link rel="stylesheet" href="/styles/auth.css">
<script src="/theme-init.js"></script>
</head>
<body>
<main class="auth-card">
  <h1>Local sign-in</h1>
  <p>Development build. Any address works, and a new one makes a new account.</p>
  <form method="post" action="/auth/dev">
    <p><input type="email" name="email" value="dev@example.com" required aria-label="Email address"></p>
    <button type="submit" class="auth-btn">Sign in</button>
  </form>
</main>
</body>
</html>
`))

// addDevLogin puts the local sign-in where "Continue with Google" goes.
func (s *Service) addDevLogin(m *http.ServeMux) bool {
	m.HandleFunc("GET /auth/google/start", onThisMachine(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = devLoginPage.Execute(w, nil)
	}))
	m.HandleFunc("POST /auth/dev", onThisMachine(s.mutation(func(w http.ResponseWriter, r *http.Request) {
		email, ok := normalizeEmail(r.PostFormValue("email"))
		if !ok {
			http.Error(w, "Enter a valid email address.", http.StatusBadRequest)
			return
		}
		u, err := s.store.userByEmail(r.Context(), email)
		if err == nil {
			_, err = s.signIn(w, r, u)
		}
		if err != nil {
			s.log.Error("local sign-in", "err", err)
			http.Error(w, "something went wrong", http.StatusInternalServerError)
			return
		}
		s.afterSignIn(w, r)
	})))
	s.log.Warn("devlogin build: anyone on this machine can sign in as any address")
	return true
}

// onThisMachine refuses requests from other machines, directly or by proxy.
func onThisMachine(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !isLoopback(host) || r.Header.Get("X-Forwarded-For") != "" {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

// userByEmail returns the user with email, creating the account if needed.
// It leaves google_sub empty, so a later Google sign-in links the account.
func (st *Store) userByEmail(ctx context.Context, email string) (User, error) {
	var u User
	err := st.db.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1)
		ON CONFLICT (email) DO UPDATE SET email = EXCLUDED.email
		RETURNING id::text, email, name`, email).Scan(&u.ID, &u.Email, &u.Name)
	return u, err
}
