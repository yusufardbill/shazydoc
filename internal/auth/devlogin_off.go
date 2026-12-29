//go:build !devlogin

package auth

import "net/http"

// Normal builds, the Docker image included, have no local sign-in: its code
// is only compiled in with -tags devlogin (see devlogin.go).
const devLoginBuild = false

func (s *Service) addDevLogin(*http.ServeMux) bool { return false }
