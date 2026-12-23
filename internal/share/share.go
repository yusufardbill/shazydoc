// Package share is public share links (M6): /p/<slug> shows one synced
// note to anyone with the link, read-only. The note is a personal note, or a
// workspace note shared by a member the workspace allows (the owner, or also
// editors when the owner turns that on).
//
// The page is a static shell (web/share.html) under the app's strict CSP
// (script-src 'self', no inline scripts); it fetches /api/p/<slug> and
// renders the Markdown with the same sanitizer as exports (markdown-it with
// raw HTML off, then DOMPurify). Note content never becomes markup on the
// server. A link shows the note's latest synced version, and stops working
// when it is revoked, when the note is trashed or deleted, or while the
// owner's plan doesn't include sharing. A workspace link also stops when its
// maker leaves the workspace or may no longer share there, or while the
// workspace's plan doesn't include sharing, or while the note isn't verified
// or is limited to some roles. Pages leave out role-only blocks and the
// frontmatter. All of those answer the same 404, so a slug can't be probed.
// Slugs are 128-bit random.
package share

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// MaxLinks is how many active links one account may have for its personal
// notes, and one workspace for its notes.
const MaxLinks = 100

// Config wires the handler to the rest of the app.
type Config struct {
	Auth identity.Authenticator
	// CanShare reports whether an account's plan includes share links.
	CanShare func(ctx context.Context, id identity.Identity) (bool, error)
	// ClientIP is the caller's IP for rate limits (proxy-aware).
	ClientIP func(r *http.Request) string
	// PublicURL is the app's origin, for the links it hands out.
	PublicURL string
	// Page is web/share.html.
	Page []byte
	// ReportURL is where readers report abuse ("" hides the link).
	ReportURL string
	Log       *slog.Logger
}

// Handler serves /api/shares, /api/p/<slug> and /p/<slug>.
type Handler struct {
	cfg      Config
	db       *pgxpool.Pool
	mux      *http.ServeMux
	publicRL *ratelimit.Limiter
	readRL   *ratelimit.Limiter
	imageRL  *ratelimit.Limiter
	writeRL  *ratelimit.Limiter
	now      func() time.Time
}

// New builds the handler.
func New(pool *pgxpool.Pool, cfg Config) *Handler {
	if cfg.ClientIP == nil {
		cfg.ClientIP = func(r *http.Request) string { return r.RemoteAddr }
	}
	h := &Handler{
		cfg:      cfg,
		db:       pool,
		mux:      http.NewServeMux(),
		publicRL: ratelimit.New(120, time.Minute),
		readRL:   ratelimit.New(120, time.Minute),
		imageRL:  ratelimit.New(600, time.Minute),
		writeRL:  ratelimit.New(30, time.Minute),
		now:      time.Now,
	}
	m := h.mux
	m.HandleFunc("GET /api/shares", h.handleList)
	m.HandleFunc("POST /api/shares", h.handleCreate)
	m.HandleFunc("PATCH /api/shares/{slug}", h.handleUpdate)
	m.HandleFunc("DELETE /api/shares/{slug}", h.handleRevoke)
	m.HandleFunc("GET /api/p/{slug}", h.handlePublicJSON)
	m.HandleFunc("GET /api/p/{slug}/images/{id}", h.handlePublicImage)
	m.HandleFunc("GET /p/{slug}", h.handlePage)
	notFound := func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") }
	m.HandleFunc("/api/shares/", notFound)
	m.HandleFunc("/api/p/", notFound)
	m.HandleFunc("/p/", h.servePage404)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.cfg.Log.Error(what, "err", err)
	jsonError(w, http.StatusInternalServerError, "something went wrong")
}

var (
	slugRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	noteRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func newSlug() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (h *Handler) url(slug string) string { return h.cfg.PublicURL + "/p/" + slug }

// ---------- owner endpoints ----------

// Link is one share link as its owner sees it.
type Link struct {
	Slug      string    `json:"slug"`
	URL       string    `json:"url"`
	NoteID    string    `json:"note_id"`
	Title     string    `json:"title"`
	NoIndex   bool      `json:"noindex"`
	CreatedAt time.Time `json:"created_at"`
	// Paused says why a workspace link is paused because of its note, "" otherwise.
	Paused string `json:"paused,omitempty"`
	// Live is false while the note is trashed or deleted (the page answers
	// 404 until it is restored), and for a workspace link also while its
	// maker may not share or the workspace's plan doesn't include sharing.
	Live bool `json:"live"`
	// For workspace links: who made it, and whether the caller may change
	// or stop it (its maker, or the workspace owner).
	WorkspaceID string `json:"workspace_id,omitempty"`
	CreatedBy   string `json:"created_by,omitempty"`
	CanManage   bool   `json:"can_manage,omitempty"`
}

func (h *Handler) caller(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
	id, ok := h.cfg.Auth(w, r, mutation)
	if !ok {
		return id, false
	}
	rl := h.readRL
	if mutation {
		rl = h.writeRL
	}
	if !rl.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return id, false
	}
	return id, true
}

func (h *Handler) canShare(ctx context.Context, id identity.Identity) (bool, error) {
	if h.cfg.CanShare == nil {
		return true, nil
	}
	return h.cfg.CanShare(ctx, id)
}

const linkCols = `l.slug, l.note_id, coalesce(n.title, ''), l.noindex, l.created_at,
	coalesce(n.deleted_at IS NULL AND NOT n.is_trashed, false)`

func (h *Handler) scanLink(row pgx.Row) (Link, error) {
	var l Link
	err := row.Scan(&l.Slug, &l.NoteID, &l.Title, &l.NoIndex, &l.CreatedAt, &l.Live)
	l.URL = h.url(l.Slug)
	return l, err
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, false)
	if !ok {
		return
	}
	can, err := h.canShare(r.Context(), id)
	if err != nil {
		h.fail(w, "share entitlement", err)
		return
	}
	if ws := r.URL.Query().Get("workspace_id"); ws != "" {
		h.listWorkspace(w, r, id, ws)
		return
	}
	rows, err := h.db.Query(r.Context(), `SELECT `+linkCols+` FROM share_links l
		LEFT JOIN notes n ON n.user_id = l.user_id AND n.id = l.note_id
		WHERE l.user_id = $1 AND l.workspace_id IS NULL AND l.revoked_at IS NULL ORDER BY l.created_at DESC`, id.UserID)
	if err != nil {
		h.fail(w, "list shares", err)
		return
	}
	links, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Link, error) { return h.scanLink(r) })
	if err != nil {
		h.fail(w, "list shares", err)
		return
	}
	if links == nil {
		links = []Link{}
	}
	// can_share false with links: the plan ended, so they are paused.
	writeJSON(w, http.StatusOK, map[string]any{"links": links, "can_share": can, "max_links": MaxLinks})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

var errLimit = errors.New("limit")

func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	var in struct {
		NoteID      string `json:"note_id"`
		NoIndex     *bool  `json:"noindex"`
		WorkspaceID string `json:"workspace_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !noteRe.MatchString(in.NoteID) {
		jsonError(w, http.StatusBadRequest, "invalid note id")
		return
	}
	noindex := in.NoIndex == nil || *in.NoIndex
	if in.WorkspaceID != "" {
		h.createWorkspace(w, r, id, in.WorkspaceID, in.NoteID, noindex)
		return
	}
	can, err := h.canShare(r.Context(), id)
	if err != nil {
		h.fail(w, "share entitlement", err)
		return
	}
	if !can {
		jsonError(w, http.StatusForbidden, "Public share links are part of the Pro plans.")
		return
	}
	var link Link
	created := false
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		created = false
		// Serialize per user so the limit and the one-link-per-note rule hold.
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('share:' || $1, 0))`, id.UserID); err != nil {
			return err
		}
		var live bool
		err := tx.QueryRow(r.Context(), `SELECT deleted_at IS NULL AND NOT is_trashed FROM notes WHERE user_id = $1 AND id = $2`,
			id.UserID, in.NoteID).Scan(&live)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
			return pgx.ErrNoRows
		}
		if err != nil {
			return err
		}
		q := `SELECT ` + linkCols + ` FROM share_links l LEFT JOIN notes n ON n.user_id = l.user_id AND n.id = l.note_id
			WHERE l.user_id = $1 AND l.note_id = $2 AND l.workspace_id IS NULL AND l.revoked_at IS NULL`
		link, err = h.scanLink(tx.QueryRow(r.Context(), q, id.UserID, in.NoteID))
		if err == nil {
			return nil // already shared: same link
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var n int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM share_links WHERE user_id = $1 AND workspace_id IS NULL AND revoked_at IS NULL`, id.UserID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxLinks {
			return errLimit
		}
		slug := newSlug()
		if _, err := tx.Exec(r.Context(), `INSERT INTO share_links (slug, user_id, note_id, noindex) VALUES ($1, $2, $3, $4)`,
			slug, id.UserID, in.NoteID, noindex); err != nil {
			return err
		}
		if err := audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: audit.ShareCreate,
			Detail: map[string]any{"note_id": in.NoteID, "noindex": noindex}}); err != nil {
			return err
		}
		created = true
		link, err = h.scanLink(tx.QueryRow(r.Context(), q, id.UserID, in.NoteID))
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		jsonError(w, http.StatusNotFound, "Sync this note first, then share it.")
	case errors.Is(err, errLimit):
		jsonError(w, http.StatusConflict, "You can have up to "+strconv.Itoa(MaxLinks)+" share links. Stop sharing one first.")
	case err != nil:
		h.fail(w, "create share", err)
	default:
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, link)
	}
}

func (h *Handler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	var in struct {
		NoIndex bool `json:"noindex"`
	}
	if !slugRe.MatchString(slug) || !decode(w, r, &in) {
		if !slugRe.MatchString(slug) {
			jsonError(w, http.StatusNotFound, "not found")
		}
		return
	}
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var noteID, wsID string
		err := tx.QueryRow(r.Context(), `UPDATE share_links SET noindex = $3 WHERE slug = $1 AND revoked_at IS NULL AND `+mayManage+`
			RETURNING note_id, coalesce(workspace_id::text, '')`, slug, id.UserID, in.NoIndex).Scan(&noteID, &wsID)
		if err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.ShareUpdate,
			Detail: map[string]any{"note_id": noteID, "noindex": in.NoIndex}})
	})
	h.answerChange(w, "update share", err)
}

func (h *Handler) handleRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if !slugRe.MatchString(slug) {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var noteID, wsID string
		err := tx.QueryRow(r.Context(), `UPDATE share_links SET revoked_at = now() WHERE slug = $1 AND revoked_at IS NULL AND `+mayManage+`
			RETURNING note_id, coalesce(workspace_id::text, '')`, slug, id.UserID).Scan(&noteID, &wsID)
		if err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.ShareRevoke,
			Detail: map[string]any{"note_id": noteID}})
	})
	h.answerChange(w, "revoke share", err)
}

// mayManage limits an UPDATE of share_links to rows the caller ($2) may
// change: their own links, and every link in a workspace they own.
const mayManage = `(user_id = $2 OR (workspace_id IS NOT NULL AND EXISTS (SELECT 1 FROM workspace_members m
	WHERE m.workspace_id = share_links.workspace_id AND m.user_id = $2 AND m.role = 'owner')))`

func (h *Handler) answerChange(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		jsonError(w, http.StatusNotFound, "This share link doesn't exist anymore.")
	case err != nil:
		h.fail(w, what, err)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// ---------- public ----------

type public struct {
	Title     string    `json:"title"`
	ContentMD string    `json:"content_md"`
	UpdatedAt time.Time `json:"updated_at"`
	ReportURL string    `json:"report_url,omitempty"`
	noindex   bool
	ownerID   string  // the link's maker, whose personal images a personal note uses
	wsID      *string // set for a workspace note
}

// show fills in what a public reader gets: no role-only blocks (a reader has
// no role) and no frontmatter, with the title taken from what is left.
func (p *public) show(content string) {
	content = core.Body(core.FilterLens(content, ""))
	p.Title, _ = core.DeriveMeta(content)
	p.ContentMD = content
}

// lookup finds a slug that may be shown now. withContent false skips the
// note body (for the HTML shell).
func (h *Handler) lookup(ctx context.Context, slug string, withContent bool) (public, bool, error) {
	var p public
	if !slugRe.MatchString(slug) {
		return p, false, nil
	}
	content := `''`
	if withContent {
		content = `n.content_md`
	}
	var maker identity.Identity
	var wsID *string
	err := h.db.QueryRow(ctx, `SELECT l.noindex, l.user_id::text, u.email, l.workspace_id::text
		FROM share_links l JOIN users u ON u.id = l.user_id
		WHERE l.slug = $1 AND l.revoked_at IS NULL`, slug).Scan(&p.noindex, &maker.UserID, &maker.Email, &wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	p.ownerID, p.wsID = maker.UserID, wsID
	if wsID != nil {
		return h.lookupWorkspace(ctx, p, slug)
	}
	var text string
	err = h.db.QueryRow(ctx, `SELECT `+content+`, n.updated_at
		FROM share_links l JOIN notes n ON n.user_id = l.user_id AND n.id = l.note_id
		WHERE l.slug = $1 AND l.revoked_at IS NULL AND l.workspace_id IS NULL
		  AND n.deleted_at IS NULL AND NOT n.is_trashed`, slug).
		Scan(&text, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	can, err := h.canShare(ctx, maker)
	if err != nil || !can {
		return p, false, err
	}
	p.show(text)
	p.ReportURL = h.cfg.ReportURL
	return p, true, nil
}

func (h *Handler) publicAllowed(w http.ResponseWriter, r *http.Request) bool {
	if h.publicRL.Allow(h.cfg.ClientIP(r)) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	return false
}

func (h *Handler) handlePublicJSON(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex")
	if !h.publicAllowed(w, r) {
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return
	}
	p, ok, err := h.lookup(r.Context(), r.PathValue("slug"), true)
	if err != nil {
		h.fail(w, "public share", err)
		return
	}
	if !ok {
		jsonError(w, http.StatusNotFound, "This link doesn't exist or is no longer shared.")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

var imageIDRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// handlePublicImage serves an image that the shared note shows, from the
// note's scope (the maker's personal images or the workspace's). Any other
// image, or one in a role-only block the page leaves out, is a 404.
func (h *Handler) handlePublicImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex")
	if !h.imageRL.Allow(h.cfg.ClientIP(r)) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return
	}
	id := r.PathValue("id")
	p, ok, err := h.lookup(r.Context(), r.PathValue("slug"), true)
	if err != nil {
		h.fail(w, "public share image", err)
		return
	}
	if !ok || !imageIDRe.MatchString(id) || !strings.Contains(p.ContentMD, "img:"+id) {
		jsonError(w, http.StatusNotFound, "This image isn't shared.")
		return
	}
	var mime string
	var data []byte
	if p.wsID != nil {
		err = h.db.QueryRow(r.Context(), `SELECT mime, data FROM workspace_images WHERE workspace_id = $1 AND id = $2`, *p.wsID, id).Scan(&mime, &data)
	} else {
		err = h.db.QueryRow(r.Context(), `SELECT mime, data FROM images WHERE user_id = $1 AND id = $2`, p.ownerID, id).Scan(&mime, &data)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "This image isn't shared.")
		return
	}
	if err != nil {
		h.fail(w, "public share image", err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Short, so a stopped link stops showing its images soon.
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(data)
}

func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request) {
	if !h.publicAllowed(w, r) {
		h.writePage(w, http.StatusTooManyRequests, true)
		return
	}
	p, ok, err := h.lookup(r.Context(), r.PathValue("slug"), false)
	if err != nil {
		h.cfg.Log.Error("public share page", "err", err)
		h.writePage(w, http.StatusInternalServerError, true)
		return
	}
	if !ok {
		h.writePage(w, http.StatusNotFound, true)
		return
	}
	h.writePage(w, http.StatusOK, p.noindex)
}

func (h *Handler) servePage404(w http.ResponseWriter, r *http.Request) {
	h.writePage(w, http.StatusNotFound, true)
}

// writePage sends the static shell; its script loads the note.
func (h *Handler) writePage(w http.ResponseWriter, status int, noindex bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if noindex {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(h.cfg.Page)))
	w.WriteHeader(status)
	_, _ = w.Write(h.cfg.Page)
}
