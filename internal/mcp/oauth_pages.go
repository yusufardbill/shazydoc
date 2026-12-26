package mcp

import (
	"html/template"
	"net/http"
)

// The sign-in and consent pages an MCP client sends the user to. They use
// the same look as the sign-in link pages.
var oauthTmpl = template.Must(template.New("oauth").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<meta name="referrer" content="no-referrer">
{{if .Continue}}<meta http-equiv="refresh" content="0;url={{.Continue}}">{{end}}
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
  {{if .Continue}}
    <a class="auth-btn" href="{{.Continue}}">Continue</a>
  {{else if .SignIn}}
    {{if .Google}}<a class="auth-btn" href="/auth/google/start">Continue with Google</a>{{end}}
    <a class="auth-btn{{if .Google}} auth-btn-secondary{{end}}" href="/?account=sign-in">Sign in with email</a>
    <p class="auth-note">{{.EmailNo}}</p>
  {{else if .Consent}}
    <form method="post" action="/oauth/authorize">
      <input type="hidden" name="csrf" value="{{.CSRF}}">
      {{range .Params}}<input type="hidden" name="{{.Name}}" value="{{.Value}}">
      {{end}}
      {{if .Blocked}}
        <p class="auth-warn">{{.Blocked}}</p>
      {{else}}
        <fieldset class="auth-choice">
          <legend>Personal notes</legend>
          <label><input type="radio" name="access" value="read"{{if eq .Access "read"}} checked{{end}}>
            <span><strong>Read only</strong><br>List, read and search your notes.</span></label>
          <label><input type="radio" name="access" value="propose"{{if eq .Access "propose"}} checked{{end}}>
            <span><strong>Propose only</strong><br>Also suggest new notes and edits. Nothing changes until you accept it in AI review.</span></label>
          <label><input type="radio" name="access" value="write"{{if eq .Access "write"}} checked{{end}}>
            <span><strong>Read &amp; write</strong><br>Also create notes and edit them. The old version stays in note history.</span></label>
        </fieldset>
        {{if .Spaces}}<fieldset class="auth-choice auth-spaces">
          <legend>Workspaces</legend>
          {{range .Spaces}}<label><strong>{{.Name}}</strong>
            <select name="workspace_{{.ID}}">
              <option value="off" selected>Off</option>
              <option value="read">Read only</option>
              {{if .MayPropose}}<option value="propose">Propose only</option>{{end}}
            </select></label>
          {{end}}
          <p class="auth-note">In a workspace the app never changes a note itself: an owner or editor accepts what it proposes. You can change this later in Account, AI access.</p>
        </fieldset>{{end}}
      {{end}}
      <p class="auth-note">After you allow it, you go back to <strong>{{.ReturnHost}}</strong>.{{if .ClientURL}} The app identifies itself as {{.ClientURL}}.{{end}}
        {{if .Unverified}}Shazydoc hasn't verified this app's name, so only continue if you started connecting it yourself.{{end}}
        You can disconnect it any time in Account, AI access.</p>
      {{if .Localhost}}<p class="auth-warn">This app runs on your own computer (it returns to localhost). Only allow it if you started it there.</p>{{end}}
      {{if not .Blocked}}<button type="submit" class="auth-btn" name="decision" value="allow">Allow</button>{{end}}
      <button type="submit" class="auth-btn auth-btn-secondary" name="decision" value="deny">Cancel</button>
    </form>
  {{else}}
    <a class="auth-btn" href="/">Back to Shazydoc</a>
  {{end}}
</main>
</body>
</html>
`))

type oauthPage struct {
	Title, Text string

	// Continue is where the consent form's answer goes back to the app.
	Continue string

	// Sign-in page.
	SignIn  bool
	Google  bool
	EmailNo string

	// Consent page.
	Consent    bool
	Access     string // the access that starts selected: read, propose or write (what the app asked for)
	CSRF       string
	Params     []hiddenField
	ReturnHost string
	ClientURL  string // a metadata-document client's client_id
	Localhost  bool
	Unverified bool
	Spaces     []consentSpace
	Blocked    string // why Allow isn't offered (plan, token limit)
}

// consentSpace is a workspace the user can turn on for the app.
type consentSpace struct {
	ID, Name   string
	MayPropose bool
}

// spaceField starts the name of a workspace's field in the consent form.
const spaceField = "workspace_"

const oauthCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; " +
	"base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// oauthPage renders a page. The consent form posts to this origin only; its
// answer goes back to the app from a page (answerBack), not a redirect.
func (h *Handler) oauthPage(w http.ResponseWriter, status int, p oauthPage) {
	w.Header().Set("Content-Security-Policy", oauthCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	if err := oauthTmpl.Execute(w, p); err != nil {
		h.cfg.Log.Error("oauth page", "err", err)
	}
}
