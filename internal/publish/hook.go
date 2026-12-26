package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// A deploy hook is a URL that makes the user's host build the site again.
// The URL comes from the user, so a request must never reach this server's
// own network: only https on port 443, only public addresses (checked on the
// address that is dialed, after DNS), and no redirects.

const hookTimeout = 8 * time.Second

var errHookURL = errors.New("The deploy hook must be a public https:// address, without a port.")

// checkHookURL returns a cleaned hook URL, or an error for the user.
func checkHookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return "", errHookURL
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicAddr(ip) {
		return "", errHookURL
	}
	u.Fragment = ""
	return u.String(), nil
}

// hookHost is all the app shows of a saved hook: the rest of the URL works
// like a password.
func hookHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Ranges that netip doesn't count as private but that aren't the public
// internet, or that can wrap an address that isn't.
var notPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64",
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "fec0::/10"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// dialPublic refuses a connection to anything but a public address on 443.
func dialPublic(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || ap.Port() != 443 || !publicAddr(ap.Addr()) {
		return errHookURL
	}
	return nil
}

func hookClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: dialPublic}
	return &http.Client{
		Timeout: hookTimeout,
		// No proxy: it would do the dialing, past the address check.
		Transport:     &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// callHook asks the host for a build. The body is a GitHub push event cut
// down to its branch: Dokploy builds only when the branch matches the
// application's, and hooks that don't read the body work too. The returned
// error is safe to show; it never holds the URL.
func (h *Handler) callHook(ctx context.Context, hook, branch string) error {
	body, _ := json.Marshal(map[string]any{
		"ref":         "refs/heads/" + branch,
		"head_commit": map[string]string{"message": "Content update from Shazydoc"},
	})
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hookTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook, strings.NewReader(string(body)))
	if err != nil {
		return errHookURL
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Shazydoc")
	req.Header.Set("X-GitHub-Event", "push")
	resp, err := h.cfg.HookClient.Do(req)
	if err != nil {
		if errors.Is(err, errHookURL) {
			return errHookURL
		}
		return errors.New("The deploy hook didn't answer.")
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 4<<10)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return fmt.Errorf("The deploy hook answered %d. Check that the branch is the one your host builds.", resp.StatusCode)
	}
	return fmt.Errorf("The deploy hook answered %d. Check the hook's address, and that automatic deploys are on.", resp.StatusCode)
}

// deployResult is what the app hears about a rebuild: started, failed (with
// the reason) or none when the site has no hook.
type deployResult struct {
	Deploy string `json:"deploy"`
	Error  string `json:"deploy_error,omitempty"`
}

func (h *Handler) deploy(ctx context.Context, siteID, hook, branch string) deployResult {
	if hook == "" {
		return deployResult{Deploy: "none"}
	}
	if err := h.callHook(ctx, hook, branch); err != nil {
		h.cfg.Log.Warn("deploy hook failed", "site_id", siteID, "err", err)
		return deployResult{Deploy: "failed", Error: err.Error()}
	}
	return deployResult{Deploy: "started"}
}
