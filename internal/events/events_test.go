package events

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/identity"
)

func testAuth(w http.ResponseWriter, r *http.Request, _ bool) (identity.Identity, bool) {
	u := r.Header.Get("X-User")
	if u == "" {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return identity.Identity{}, false
	}
	return identity.Identity{UserID: u}, true
}

// readEvent returns the next "event:" name and its data line.
func readEvent(t *testing.T, sc *bufio.Scanner) (string, string) {
	t.Helper()
	var name string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && name != "":
			return name, strings.TrimPrefix(line, "data: ")
		}
	}
	t.Fatal("stream ended")
	return "", ""
}

func TestStream(t *testing.T) {
	hub := NewHub()
	srv := httptest.NewUnstartedServer(Handler(hub, testAuth))
	// Like the real server: short timeouts must not end the stream.
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()

	// Signed out: 401.
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", res.StatusCode)
	}

	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.Header.Set("X-User", "alice")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("headers: %v", res.Header)
	}
	sc := bufio.NewScanner(res.Body)
	if name, _ := readEvent(t, sc); name != "ready" {
		t.Fatalf("first event %q", name)
	}
	time.Sleep(600 * time.Millisecond) // past both timeouts
	hub.Send([]string{"bob"}, Event{Type: "review", Workspace: "ws-bob"})
	hub.Send([]string{"alice"}, Event{Type: "review", Workspace: "ws-1"})
	name, data := readEvent(t, sc)
	if name != "review" || data != `{"type":"review","workspace":"ws-1"}` {
		t.Fatalf("got %q %q", name, data)
	}
	if hub.Streams() != 1 {
		t.Fatalf("streams %d", hub.Streams())
	}
}

func TestStreamCap(t *testing.T) {
	hub := NewHub()
	var cancels []func()
	for i := 0; i < MaxStreamsPerUser; i++ {
		_, done, ok := hub.Subscribe("alice")
		if !ok {
			t.Fatal("refused under the cap")
		}
		cancels = append(cancels, done)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/events", nil)
	req.Header.Set("X-User", "alice")
	Handler(hub, testAuth).ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over the cap: %d", rec.Code)
	}
	for _, c := range cancels {
		c()
	}
	if hub.Streams() != 0 {
		t.Fatalf("left %d", hub.Streams())
	}
	// A full buffer never blocks Send.
	ch, done, _ := hub.Subscribe("bob")
	defer done()
	for i := 0; i < 50; i++ {
		hub.Send([]string{"bob"}, Event{Type: "review", Workspace: "w"})
	}
	if len(ch) != cap(ch) {
		t.Fatalf("buffer %d", len(ch))
	}
}
