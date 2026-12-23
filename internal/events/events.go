// Package events pushes small "something changed" nudges to signed-in
// browsers over Server-Sent Events (GET /api/events), so the sidebar's AI
// review count updates without a refresh.
//
// An event only names a workspace ("personal" for the account's own queue). It carries no note content and no count:
// the browser then reloads the count through the normal, authorized
// GET /api/workspaces. Recipients are looked up when the event is published,
// so a member who lost the role stops getting nudges at once.
//
// The hub lives in this process. With more than one server replica, a
// nudge only reaches browsers connected to the replica that published it;
// that setup would need Postgres LISTEN/NOTIFY between replicas.
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yusufardbill/shazydoc/internal/identity"
)

const (
	// MaxStreamsPerUser caps open streams per account (tabs and devices).
	MaxStreamsPerUser = 8
	heartbeat         = 25 * time.Second
	// maxStream closes a stream after a while; EventSource reconnects and
	// the session is checked again, so a signed-out session stops here too.
	maxStream = 15 * time.Minute
)

// Event is one nudge.
type Event struct {
	Type      string `json:"type"` // "review": a workspace's AI review queue changed
	Workspace string `json:"workspace"`
}

// Hub keeps the open streams by user id.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[chan Event]struct{}
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subs: map[string]map[chan Event]struct{}{}} }

// Subscribe registers a stream for userID, or returns false at the cap.
func (h *Hub) Subscribe(userID string) (chan Event, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.subs[userID]
	if len(set) >= MaxStreamsPerUser {
		return nil, nil, false
	}
	if set == nil {
		set = map[chan Event]struct{}{}
		h.subs[userID] = set
	}
	ch := make(chan Event, 8)
	set[ch] = struct{}{}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.subs[userID], ch)
		if len(h.subs[userID]) == 0 {
			delete(h.subs, userID)
		}
	}, true
}

// Send delivers e to every open stream of the given users. It never blocks:
// a stream whose buffer is full misses the nudge, which is fine because the
// next one (or the next reconnect) reloads the count anyway.
func (h *Hub) Send(userIDs []string, e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range userIDs {
		for ch := range h.subs[u] {
			select {
			case ch <- e:
			default:
			}
		}
	}
}

// Streams returns how many streams are open (for tests).
func (h *Hub) Streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, s := range h.subs {
		n += len(s)
	}
	return n
}

// ReviewChanged nudges the owners and editors of wsID that its AI review
// queue changed. Errors are logged, never returned: a missed nudge only
// means the count updates on the next sync.
func ReviewChanged(pool *pgxpool.Pool, h *Hub, log *slog.Logger) func(wsID string) {
	return func(wsID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rows, err := pool.Query(ctx, `SELECT user_id::text FROM workspace_members WHERE workspace_id = $1 AND role <> 'viewer'`, wsID)
		if err != nil {
			log.Warn("review event", "err", err)
			return
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		h.Send(ids, Event{Type: "review", Workspace: wsID})
	}
}

// Handler serves GET /api/events.
func Handler(h *Hub, auth identity.Authenticator) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id, ok := auth(w, r, false)
		if !ok {
			return
		}
		ch, done, ok := h.Subscribe(id.UserID)
		if !ok {
			http.Error(w, "Too many open connections. Close some tabs and try again.", http.StatusTooManyRequests)
			return
		}
		defer done()

		rc := http.NewResponseController(w)
		// The server's ReadTimeout would otherwise end the stream (and its
		// context) a minute in; nothing more is read from this request.
		_ = rc.SetReadDeadline(time.Time{})
		hd := w.Header()
		hd.Set("Content-Type", "text/event-stream")
		hd.Set("Cache-Control", "no-store")
		hd.Set("X-Accel-Buffering", "no") // ask nginx-style proxies not to buffer
		w.WriteHeader(http.StatusOK)
		write := func(s string) bool {
			// The server's WriteTimeout would cut a long stream, so each
			// write gets its own deadline instead.
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := w.Write([]byte(s)); err != nil {
				return false
			}
			return rc.Flush() == nil
		}
		if !write("retry: 5000\nevent: ready\ndata: {}\n\n") {
			return
		}
		tick := time.NewTicker(heartbeat)
		defer tick.Stop()
		end := time.NewTimer(maxStream)
		defer end.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-end.C:
				return
			case <-tick.C:
				if !write(": ping\n\n") {
					return
				}
			case e := <-ch:
				b, _ := json.Marshal(e)
				if !write("event: " + e.Type + "\ndata: " + string(b) + "\n\n") {
					return
				}
			}
		}
	})
}
