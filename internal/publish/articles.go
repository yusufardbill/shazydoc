package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/core"
)

type articleInput struct {
	Slug        string `json:"slug"`
	Description string `json:"description"`
	PublishedOn string `json:"published_on"` // YYYY-MM-DD, "" is today (UTC)
	Cover       string `json:"cover"`        // id of a picture in the note, or ""
	// ContentSHA256 is the hash of the note as the owner sees it. Publishing
	// stops when the synced note is different, so an edit from another
	// device or an AI tool can't go live unread.
	ContentSHA256 string `json:"content_sha256"`
}

func (in *articleInput) check(now time.Time) error {
	bad := func(msg string) error { return userError{http.StatusBadRequest, msg} }
	in.Slug = strings.TrimSpace(in.Slug)
	in.Description = strings.Join(strings.Fields(in.Description), " ")
	if len(in.Slug) > maxSlug || !slugRe.MatchString(in.Slug) {
		return bad("The address may hold lowercase letters, digits and single dashes, up to 100 characters.")
	}
	if utf8.RuneCountInString(in.Description) > maxDesc || !utf8.ValidString(in.Description) || strings.ContainsRune(in.Description, 0) {
		return bad("The description can be up to 300 characters.")
	}
	if in.PublishedOn == "" {
		in.PublishedOn = now.UTC().Format(time.DateOnly)
	}
	// A day of slack: it may already be tomorrow where the owner is.
	on, err := time.Parse(time.DateOnly, in.PublishedOn)
	if err != nil || on.Year() < 1970 {
		return bad("Pick a publish date.")
	}
	if on.After(now.UTC().Add(24 * time.Hour)) {
		return bad("The date can't be in the future: an article goes live as soon as you publish it.")
	}
	if in.Cover != "" && !imageRe.MatchString(in.Cover) || !imageRe.MatchString(in.ContentSHA256) {
		return bad("invalid request")
	}
	return nil
}

// handlePublish publishes a note, or publishes its changes.
func (h *Handler) handlePublish(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok {
		return
	}
	noteID := r.PathValue("note")
	var in articleInput
	if !decode(w, r, &in) {
		return
	}
	if !noteRe.MatchString(noteID) {
		jsonError(w, http.StatusBadRequest, "invalid note id")
		return
	}
	if err := in.check(h.now()); err != nil {
		h.answerError(w, "publish", err)
		return
	}
	if !h.entitled(w, r, id) {
		return
	}
	ctx := r.Context()
	var hook, branch string
	var out OwnerArticle
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, id.UserID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT hook_url, hook_branch FROM sites WHERE id = $1 AND user_id = $2 FOR SHARE`, siteID, id.UserID).Scan(&hook, &branch)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoSite
		}
		if err != nil {
			return err
		}
		var text string
		err = tx.QueryRow(ctx, `SELECT content_md FROM notes WHERE user_id = $1 AND id = $2 AND deleted_at IS NULL AND NOT is_trashed FOR SHARE`,
			id.UserID, noteID).Scan(&text)
		if errors.Is(err, pgx.ErrNoRows) {
			return userError{http.StatusNotFound, "Sync this note first, then publish it."}
		}
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(text))
		if hex.EncodeToString(sum[:]) != in.ContentSHA256 {
			return userError{http.StatusConflict, "The synced note is different from the one you have open, so nothing was published. Check the note, then publish again."}
		}
		a := core.ArticleOf(text)
		if a.Title == "" {
			return userError{http.StatusBadRequest, "Give the note a title first."}
		}
		if in.Description == "" {
			in.Description = a.Snippet
		}
		if in.Cover != "" && !slices.Contains(a.Images, in.Cover) {
			return userError{http.StatusBadRequest, "The cover must be a picture in the article."}
		}
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM images WHERE user_id = $1 AND id = ANY($2)`, id.UserID, a.Images).Scan(&have); err != nil {
			return err
		}
		if have < len(a.Images) {
			return userError{http.StatusConflict, "A picture in this note hasn't synced yet, so nothing was published. Sync, then publish again."}
		}
		var others int
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(bool_or(slug = $3), false) FROM articles WHERE site_id = $1 AND note_id <> $2`,
			siteID, noteID, in.Slug).Scan(&others, &taken); err != nil {
			return err
		}
		if taken {
			return userError{http.StatusConflict, "Another article on this site already uses this address."}
		}
		if others >= MaxArticles {
			return userError{http.StatusConflict, "A site can have up to " + strconv.Itoa(MaxArticles) + " articles. Unpublish one first."}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO articles (site_id, user_id, note_id, slug, title, description, cover, content_md, tags, images, note_sha256, published_on)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::text::date)
			ON CONFLICT (site_id, note_id) DO UPDATE SET slug = EXCLUDED.slug, title = EXCLUDED.title, description = EXCLUDED.description,
				cover = EXCLUDED.cover, content_md = EXCLUDED.content_md, tags = EXCLUDED.tags, images = EXCLUDED.images,
				note_sha256 = EXCLUDED.note_sha256, published_on = EXCLUDED.published_on, updated_at = now()`,
			siteID, id.UserID, noteID, in.Slug, a.Title, in.Description, in.Cover, a.Body, a.Tags, a.Images, in.ContentSHA256, in.PublishedOn); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, audit.Entry{ActorID: id.UserID, Action: audit.ArticlePublish,
			Detail: map[string]any{"site_id": siteID, "note_id": noteID}}); err != nil {
			return err
		}
		_, out, err = scanOwnerArticle(tx.QueryRow(ctx, `SELECT `+ownerArticleCols+ownerArticleFrom+` WHERE a.site_id = $1 AND a.note_id = $2`, siteID, noteID))
		return err
	})
	if err != nil {
		h.answerError(w, "publish", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Article OwnerArticle `json:"article"`
		deployResult
	}{out, h.deploy(ctx, siteID, hook, branch)})
}

// handleUnpublish works on every plan, so nobody is stuck with an article.
func (h *Handler) handleUnpublish(w http.ResponseWriter, r *http.Request) {
	id, siteID, ok := h.siteCaller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	noteID := r.PathValue("note")
	var hook, branch string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM articles a USING sites s WHERE s.id = a.site_id AND a.site_id = $1 AND a.user_id = $2 AND a.note_id = $3
			RETURNING s.hook_url, s.hook_branch`, siteID, id.UserID, noteID).Scan(&hook, &branch)
		if errors.Is(err, pgx.ErrNoRows) {
			return userError{http.StatusNotFound, "This article isn't published anymore."}
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: id.UserID, Action: audit.ArticleUnpublish,
			Detail: map[string]any{"site_id": siteID, "note_id": noteID}})
	})
	if err != nil {
		h.answerError(w, "unpublish", err)
		return
	}
	// Without the plan the site's build can't read articles, so don't start
	// one that would fail.
	if can, err := h.canPublish(ctx, id); err != nil || !can {
		hook = ""
	}
	writeJSON(w, http.StatusOK, h.deploy(ctx, siteID, hook, branch))
}
