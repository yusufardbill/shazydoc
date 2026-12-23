// Package identity is the signed-in caller, shared by the API packages so
// they don't depend on the auth package.
package identity

import "net/http"

// Identity is the signed-in caller.
type Identity struct {
	UserID string
	Email  string
}

// Authenticator checks the caller's session, and for a mutation the Origin
// and CSRF token. When it returns false it has already answered the request.
type Authenticator func(w http.ResponseWriter, r *http.Request, mutation bool) (Identity, bool)

// Browser is the signed-in browser behind a server-rendered page (such as
// the OAuth consent page). CSRF is the session's synchronizer token, for a
// hidden form field.
type Browser struct {
	Identity
	CSRF    string
	Pending bool // signed in but waiting for a device slot
}

// BrowserSession returns the request's signed-in browser; false means no
// live session.
type BrowserSession func(r *http.Request) (Browser, bool, error)
