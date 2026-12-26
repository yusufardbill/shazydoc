package publish

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/notesync"
)

// The content API: what a site's build reads with its token. It has no CORS
// headers on purpose, since a token in a web page is a token anyone can read.

type image struct {
	ID   string `json:"id"`
	URL  string `json:"url"`
	Mime string `json:"mime"`
}

type article struct {
	Slug        string    `json:"slug"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	PublishedOn string    `json:"published_on"`
	UpdatedAt   time.Time `json:"updated_at"`
	Tags        []string  `json:"tags"`
	Cover       *image    `json:"cover"`
}

type articleFull struct {
	article
	ContentMD string  `json:"content_md"`
	Images    []image `json:"images"`
}

type siteCtx struct{ id, name, userID string }

// siteOf finds the site a request's token belongs to, or answers it. A plan
// that ended is an error rather than an empty list: an empty list would make
// the site's next build drop every article.
func (h *Handler) siteOf(w http.ResponseWriter, r *http.Request) (siteCtx, bool) {
	var s siteCtx
	refuse := func() (siteCtx, bool) {
		if !h.ipRL.Allow(h.cfg.ClientIP(r)) {
			tooMany(w)
			return s, false
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="shazydoc"`)
		jsonError(w, http.StatusUnauthorized, "Send the site's token in the Authorization header: Bearer "+tokenPrefix+"…")
		return s, false
	}
	scheme, tok, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if tok = strings.TrimSpace(tok); !strings.EqualFold(scheme, "Bearer") || !wellFormed(tok) {
		return refuse()
	}
	var email string
	err := h.db.QueryRow(r.Context(), `SELECT s.id::text, s.name, u.id::text, u.email FROM sites s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1`, hashToken(tok)).Scan(&s.id, &s.name, &s.userID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse()
	}
	if err != nil {
		h.fail(w, "site token", err)
		return s, false
	}
	if !h.contentRL.Allow(s.id) {
		tooMany(w)
		return s, false
	}
	if !h.entitled(w, r, identity.Identity{UserID: s.userID, Email: email}) {
		return s, false
	}
	now := h.now()
	if _, err := h.db.Exec(r.Context(), `UPDATE sites SET last_used_at = $2 WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`,
		s.id, now, now.Add(-time.Minute)); err != nil {
		h.fail(w, "site token", err)
		return s, false
	}
	return s, true
}

func (h *Handler) imageURL(id string) string { return h.cfg.PublicURL + "/api/content/v1/images/" + id }

// liveArticles joins an article to its note: one in Trash is hidden.
const liveArticles = ` FROM articles a JOIN LATERAL ` + articleNote + ` ON n.deleted_at IS NULL AND NOT n.is_trashed`

// articleImages is the pictures of the place an article a came from.
const articleImages = `(SELECT id, mime, data FROM images WHERE a.workspace_id IS NULL AND user_id = a.user_id
	UNION ALL SELECT id, mime, data FROM workspace_images WHERE workspace_id = a.workspace_id) i`

const articleCols = `a.slug, a.title, a.description, to_char(a.published_on, 'YYYY-MM-DD'), a.updated_at, a.tags, a.cover,
	coalesce((SELECT i.mime FROM ` + articleImages + ` WHERE i.id = a.cover), '')`

func (h *Handler) scanArticle(row pgx.Row, more ...any) (article, error) {
	var a article
	var cover, mime string
	err := row.Scan(append([]any{&a.Slug, &a.Title, &a.Description, &a.PublishedOn, &a.UpdatedAt, &a.Tags, &cover, &mime}, more...)...)
	a.UpdatedAt = a.UpdatedAt.UTC()
	if mime != "" {
		a.Cover = &image{ID: cover, URL: h.imageURL(cover), Mime: mime}
	}
	return a, err
}

func (h *Handler) handleArticles(w http.ResponseWriter, r *http.Request) {
	s, ok := h.siteOf(w, r)
	if !ok {
		return
	}
	rows, err := h.db.Query(r.Context(), `SELECT `+articleCols+liveArticles+`
		WHERE a.site_id = $1 ORDER BY a.published_on DESC, a.created_at DESC`, s.id)
	if err != nil {
		h.fail(w, "content list", err)
		return
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (article, error) { return h.scanArticle(r) })
	if err != nil {
		h.fail(w, "content list", err)
		return
	}
	if list == nil {
		list = []article{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"site": s.name, "articles": list})
}

func (h *Handler) handleArticle(w http.ResponseWriter, r *http.Request) {
	s, ok := h.siteOf(w, r)
	if !ok {
		return
	}
	var ids []string
	var articleID string
	out := articleFull{Images: []image{}}
	var err error
	out.article, err = h.scanArticle(h.db.QueryRow(r.Context(), `SELECT `+articleCols+`, a.content_md, a.images, a.id::text`+liveArticles+`
		WHERE a.site_id = $1 AND a.slug = $2`, s.id, r.PathValue("slug")), &out.ContentMD, &ids, &articleID)
	if errors.Is(err, pgx.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "No article is published at this address.")
		return
	}
	if err != nil {
		h.fail(w, "content article", err)
		return
	}
	rows, err := h.db.Query(r.Context(), `SELECT i.id, i.mime FROM articles a, LATERAL `+articleImages+`
		WHERE a.id = $1 AND i.id = ANY($2) ORDER BY array_position($2, i.id)`, articleID, ids)
	if err != nil {
		h.fail(w, "content images", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var i image
		if err := rows.Scan(&i.ID, &i.Mime); err != nil {
			h.fail(w, "content images", err)
			return
		}
		i.URL = h.imageURL(i.ID)
		out.Images = append(out.Images, i)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "content images", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleImage serves a picture that one of the site's articles shows. Any
// other picture of the owner is a 404.
func (h *Handler) handleImage(w http.ResponseWriter, r *http.Request) {
	s, ok := h.siteOf(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var mime string
	var data []byte
	err := h.db.QueryRow(r.Context(), `SELECT i.mime, i.data`+liveArticles+`, LATERAL `+articleImages+`
		WHERE a.site_id = $1 AND i.id = $2 AND i.id = ANY(a.images) LIMIT 1`, s.id, id).Scan(&mime, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "No published article uses this image.")
		return
	}
	if err != nil {
		h.fail(w, "content image", err)
		return
	}
	notesync.WriteImage(w, mime, data)
}
