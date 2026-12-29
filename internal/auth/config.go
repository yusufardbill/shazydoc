// Package auth implements accounts, sessions and devices (milestone M2):
// Google sign-in, session cookies, CSRF and the device limit.
package auth

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Config is read from the environment by FromEnv.
type Config struct {
	PublicURL          string // e.g. https://shazydoc.cloud (no trailing slash)
	TrustProxy         bool   // read the client IP from X-Forwarded-For (behind Traefik)
	GoogleClientID     string
	GoogleClientSecret string
	SMTP               SMTPMailer
	// AdminContact is where the pricing page's "Chat with Admin" button
	// goes (ADMIN_CONTACT_URL); "" hides the button.
	AdminContact string
}

// ContactURL checks ADMIN_CONTACT_URL: an https:// or mailto: address.
func ContactURL(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || !(u.Scheme == "https" && u.Host != "" || u.Scheme == "mailto" && u.Opaque != "") {
		return "", fmt.Errorf("ADMIN_CONTACT_URL must be an https:// or mailto: address")
	}
	return v, nil
}

// FromEnv builds a Config. port is used for the default PublicURL.
func FromEnv(getenv func(string) string, port string) (Config, error) {
	c := Config{
		PublicURL:          strings.TrimRight(getenv("PUBLIC_URL"), "/"),
		TrustProxy:         getenv("TRUST_PROXY") == "true",
		GoogleClientID:     getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret: getenv("GOOGLE_CLIENT_SECRET"),
		SMTP: SMTPMailer{
			Host:     getenv("SMTP_HOST"),
			Port:     getenv("SMTP_PORT"),
			Username: getenv("SMTP_USERNAME"),
			Password: getenv("SMTP_PASSWORD"),
			From:     getenv("SMTP_FROM"),
			TLS:      getenv("SMTP_TLS"),
		},
	}
	if c.PublicURL == "" {
		c.PublicURL = "http://localhost:" + port
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return c, errors.New("PUBLIC_URL must look like https://note.example.com")
	}
	if (c.GoogleClientID == "") != (c.GoogleClientSecret == "") {
		return c, errors.New("set both GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET, or neither")
	}
	if !isLoopback(u.Hostname()) {
		if devLoginBuild {
			return c, errors.New("this binary was built with -tags devlogin, which is for localhost only: build it without the tag")
		}
		if !c.GoogleEnabled() {
			return c, errors.New("GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET are required when PUBLIC_URL isn't localhost: Google is the only way to sign in")
		}
	}
	if c.SMTP.Host != "" {
		if c.SMTP.From == "" {
			return c, errors.New("SMTP_FROM is required when SMTP_HOST is set")
		}
		if c.SMTP.TLS == "" {
			c.SMTP.TLS = "starttls"
		}
		if c.SMTP.TLS != "starttls" && c.SMTP.TLS != "tls" {
			return c, errors.New(`SMTP_TLS must be "starttls" or "tls"`)
		}
		if c.SMTP.Port == "" {
			c.SMTP.Port = map[string]string{"starttls": "587", "tls": "465"}[c.SMTP.TLS]
		}
	}
	return c, nil
}

// isLoopback reports whether host only reaches this machine.
func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsLoopback()
}

// GoogleEnabled reports whether Google sign-in is configured.
func (c Config) GoogleEnabled() bool { return c.GoogleClientID != "" }

func (c Config) origin() string {
	u, _ := url.Parse(c.PublicURL)
	return u.Scheme + "://" + u.Host
}
