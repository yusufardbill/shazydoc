package auth

import (
	"html/template"
	"net/http"
)

// Small server-rendered pages for the email link. The link opens a confirm
// page; only the POST signs in, so mail scanners that prefetch links can't
// use up the single-use token.
var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{.Title}} — Shazydoc</title>
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="/styles/tokens.css">
<link rel="stylesheet" href="/styles/auth.css">
<script src="/theme-init.js"></script>
</head>
<body>
<main class="auth-card">
  <div class="brand"><span class="brand-name">shazydoc<span class="brand-dot">.</span></span></div>
  <h1>{{.Title}}</h1>
  <p>{{.Text}}</p>
  {{if .Token}}
  <form method="post" action="/auth/verify">
    <input type="hidden" name="token" value="{{.Token}}">
    <button type="submit" class="auth-btn">Sign in</button>
  </form>
  {{else}}
  <a class="auth-btn" href="/">Back to Shazydoc</a>
  {{end}}
</main>
</body>
</html>
`))

const pageCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

type page struct {
	Title string
	Text  string
	Token string
}

func renderPage(w http.ResponseWriter, status int, p page) {
	w.Header().Set("Content-Security-Policy", pageCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, p)
}

func linkExpiredPage(w http.ResponseWriter) {
	renderPage(w, http.StatusBadRequest, page{
		Title: "This link doesn't work anymore",
		Text:  "Sign-in links work once and expire after 15 minutes. Open the Account menu in Shazydoc to get a new one.",
	})
}
