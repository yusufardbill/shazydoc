package publish

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
)

const tokenPrefix = "shz_site_"

func newToken() (tok string, hash []byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	tok = tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return tok, hashToken(tok)
}

func hashToken(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

func wellFormed(tok string) bool {
	return strings.HasPrefix(tok, tokenPrefix) && len(tok) == len(tokenPrefix)+43
}

// Site is a site as its owner sees it. The token is shown once and never
// listed (Hint is its last 4 characters); of the deploy hook only the host.
type Site struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Hint       string         `json:"hint"`
	HookHost   string         `json:"hook_host"`
	HookBranch string         `json:"hook_branch"`
	CreatedAt  time.Time      `json:"created_at"`
	LastUsedAt *time.Time     `json:"last_used_at"`
	Articles   []OwnerArticle `json:"articles"`
}

// OwnerArticle is a published article in the owner's list.
type OwnerArticle struct {
	NoteID      string    `json:"note_id"`
	Slug        string    `json:"slug"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Cover       string    `json:"cover"`
	PublishedOn string    `json:"published_on"`
	UpdatedAt   time.Time `json:"updated_at"`
	// NoteSHA256 is the hash of the note as it was published, so the app can
	// tell whether the text on screen is newer, synced or not.
	NoteSHA256 string `json:"note_sha256"`
	// Changed: the synced note was edited after it was published.
	Changed bool `json:"changed"`
	// Live is false while the note is in Trash: the site doesn't get it.
	Live bool `json:"live"`
}

const siteCols = `id::text, name, hint, hook_url, hook_branch, created_at, last_used_at`

func scanSite(row pgx.Row) (Site, error) {
	s := Site{Articles: []OwnerArticle{}}
	var hook string
	err := row.Scan(&s.ID, &s.Name, &s.Hint, &hook, &s.HookBranch, &s.CreatedAt, &s.LastUsedAt)
	if hook != "" {
		s.HookHost = hookHost(hook)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoSite
	}
	return s, err
}

// articleNote is the note an article a came from: a personal one, or one in
// a workspace.
const articleNote = `(SELECT content_md, deleted_at, is_trashed FROM notes
		WHERE a.workspace_id IS NULL AND user_id = a.user_id AND id = a.note_id
	UNION ALL SELECT content_md, deleted_at, is_trashed FROM workspace_notes
		WHERE workspace_id = a.workspace_id AND id = a.note_id) n`

const ownerArticleCols = `a.site_id::text, a.note_id, a.slug, a.title, a.description, a.cover, to_char(a.published_on, 'YYYY-MM-DD'), a.updated_at, a.note_sha256,
	coalesce(encode(sha256(convert_to(n.content_md, 'UTF8')), 'hex') <> a.note_sha256, false),
	coalesce(n.deleted_at IS NULL AND NOT n.is_trashed, false)`

const ownerArticleFrom = ` FROM articles a LEFT JOIN LATERAL ` + articleNote + ` ON true`

func scanOwnerArticle(row pgx.Row) (site string, a OwnerArticle, err error) {
	err = row.Scan(&site, &a.NoteID, &a.Slug, &a.Title, &a.Description, &a.Cover, &a.PublishedOn, &a.UpdatedAt, &a.NoteSHA256, &a.Changed, &a.Live)
	return site, a, err
}

func (h *Handler) sites(ctx context.Context, userID string) ([]Site, error) {
	rows, err := h.db.Query(ctx, `SELECT `+siteCols+` FROM sites WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	sites, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Site, error) { return scanSite(r) })
	if err != nil {
		return nil, err
	}
	if len(sites) == 0 {
		return []Site{}, nil
	}
	at := map[string]int{}
	for i, s := range sites {
		at[s.ID] = i
	}
	rows, err = h.db.Query(ctx, `SELECT `+ownerArticleCols+ownerArticleFrom+`
		WHERE a.user_id = $1 ORDER BY a.published_on DESC, a.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		site, a, err := scanOwnerArticle(rows)
		if err != nil {
			return nil, err
		}
		if i, ok := at[site]; ok {
			sites[i].Articles = append(sites[i].Articles, a)
		}
	}
	return sites, rows.Err()
}

func (h *Handler) handleListSites(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, false)
	if !ok {
		return
	}
	can, err := h.canPublish(r.Context(), id)
	if err != nil {
		h.fail(w, "publish entitlement", err)
		return
	}
	sites, err := h.sites(r.Context(), id.UserID)
	if err != nil {
		h.fail(w, "list sites", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": sites, "can_publish": can, "max_sites": MaxSites,
		"endpoint": h.cfg.PublicURL + "/api/content/v1"})
}

var branchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

type siteInput struct {
	Name       *string `json:"name"`
	HookURL    *string `json:"hook_url"`
	HookBranch *string `json:"hook_branch"`
}

// clean checks the fields that were sent and tidies them.
func (in *siteInput) clean() error {
	if in.Name != nil {
		name := strings.Join(strings.Fields(*in.Name), " ")
		if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > maxSiteName {
			return userError{http.StatusBadRequest, "Name the site (up to 60 characters), for example its address."}
		}
		in.Name = &name
	}
	if in.HookURL != nil {
		u, err := checkHookURL(*in.HookURL)
		if err != nil {
			return userError{http.StatusBadRequest, err.Error()}
		}
		in.HookURL = &u
	}
	if in.HookBranch != nil {
		b := strings.TrimSpace(*in.HookBranch)
		if b == "" {
			b = "main"
		}
		if !branchRe.MatchString(b) {
			return userError{http.StatusBadRequest, "That isn't a branch name."}
		}
		in.HookBranch = &b
	}
	return nil
}

func (h *Handler) handleCreateSite(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	var in siteInput
	if !decode(w, r, &in) || !h.entitled(w, r, id) {
		return
	}
	if in.Name == nil {
		in.Name = new(string) // clean asks for a name
	}
	if err := in.clean(); err != nil {
		h.answerError(w, "create site", err)
		return
	}
	hook, branch := "", "main"
	if in.HookURL != nil {
		hook = *in.HookURL
	}
	if in.HookBranch != nil {
		branch = *in.HookBranch
	}
	tok, hash := newToken()
	var site Site
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if err := lockUser(r.Context(), tx, id.UserID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM sites WHERE user_id = $1`, id.UserID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxSites {
			return errMaxSites
		}
		var err error
		site, err = scanSite(tx.QueryRow(r.Context(), `INSERT INTO sites (user_id, name, token_hash, hint, hook_url, hook_branch)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+siteCols, id.UserID, *in.Name, hash, tok[len(tok)-4:], hook, branch))
		if err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: audit.SiteCreate,
			Detail: map[string]any{"site_id": site.ID, "hook": hook != ""}})
	})
	if err != nil {
		h.answerError(w, "create site", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"site": site, "secret": tok})
}

func (h *Handler) handleUpdateSite(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok {
		return
	}
	var in siteInput
	if !decode(w, r, &in) {
		return
	}
	if err := in.clean(); err != nil {
		h.answerError(w, "update site", err)
		return
	}
	var site Site
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var err error
		site, err = scanSite(tx.QueryRow(r.Context(), `UPDATE sites SET name = coalesce($3, name), hook_url = coalesce($4, hook_url),
			hook_branch = coalesce($5, hook_branch) WHERE id = $1 AND user_id = $2 RETURNING `+siteCols,
			siteID, id.UserID, in.Name, in.HookURL, in.HookBranch))
		if err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: audit.SiteUpdate,
			Detail: map[string]any{"site_id": siteID, "hook_changed": in.HookURL != nil}})
	})
	if err != nil {
		h.answerError(w, "update site", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hook_host": site.HookHost})
}

func (h *Handler) handleDeleteSite(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok {
		return
	}
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM sites WHERE id = $1 AND user_id = $2`, siteID, id.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNoSite
		}
		return audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: audit.SiteDelete, Detail: map[string]any{"site_id": siteID}})
	})
	if err != nil {
		h.answerError(w, "delete site", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok || !h.entitled(w, r, id) {
		return
	}
	tok, hash := newToken()
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE sites SET token_hash = $3, hint = $4, last_used_at = NULL WHERE id = $1 AND user_id = $2`,
			siteID, id.UserID, hash, tok[len(tok)-4:])
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNoSite
		}
		return audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: audit.SiteTokenRotate, Detail: map[string]any{"site_id": siteID}})
	})
	if err != nil {
		h.answerError(w, "replace site token", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": tok})
}

func (h *Handler) handleDeploy(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok || !h.entitled(w, r, id) {
		return
	}
	var hook, branch string
	err := h.db.QueryRow(r.Context(), `SELECT hook_url, hook_branch FROM sites WHERE id = $1 AND user_id = $2`, siteID, id.UserID).Scan(&hook, &branch)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoSite
	}
	if err != nil {
		h.answerError(w, "deploy site", err)
		return
	}
	writeJSON(w, http.StatusOK, h.deploy(r.Context(), siteID, hook, branch))
}
