package notesync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Images in notes are written as ![alt](img:<id>), where id is the SHA-256
// of the image's bytes. The app resizes and stores them in the browser, and
// uploads the ones the server is missing after it pushes notes; another
// device downloads an image when it shows it. An image no live note refers
// to any more (and no published article uses) is deleted an hour after its
// upload, on the scope's next upload, so removing it from a note frees its
// room.
const (
	MaxImageBytes      = 2 << 20   // one image; the app sends at most 1600 px WebP
	MaxScopeImageBytes = 500 << 20 // ceiling per scope; personal images go by the plan quota
	maxImageCheck      = 200
	orphanAfter        = time.Hour
)

var imageIDRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// http.DetectContentType names these from the file's first bytes.
var imageTypes = map[string]bool{"image/webp": true, "image/jpeg": true, "image/png": true, "image/gif": true}

var (
	ErrImageQuota = errors.New("image storage full")
	ErrNoImage    = errors.New("image not found")
)

// imageLimit is the most image bytes a plan quota of q allows.
func imageLimit(q int64) int64 {
	if q <= 0 {
		return 0
	}
	return min(q, MaxScopeImageBytes)
}

// imageRoom is the scope's image limit: the plan quota for personal images,
// the ceiling for a workspace.
func (s Scope) imageRoom() int64 {
	if s.workspace {
		return MaxScopeImageBytes
	}
	return imageLimit(s.maxImageBytes)
}

func (st *Store) imageUsage(ctx context.Context, q querier, s Scope) (int64, error) {
	var n int64
	err := q.QueryRow(ctx, `SELECT coalesce(sum(size), 0) FROM `+s.images+` WHERE `+s.key+` = $1`, s.id).Scan(&n)
	return n, err
}

// MissingImages returns which of ids the scope doesn't have, and how many
// image bytes it still has room for.
func (st *Store) MissingImages(ctx context.Context, s Scope, ids []string) ([]string, int64, error) {
	missing := []string{}
	var room int64
	err := st.read(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM `+s.images+` WHERE `+s.key+` = $1 AND id = ANY($2)`, s.id, ids)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			have[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			if !have[id] {
				missing = append(missing, id)
			}
		}
		used, err := st.imageUsage(ctx, tx, s)
		room = max(s.imageRoom()-used, 0)
		return err
	})
	return missing, room, err
}

// PutImage stores an image (already checked: id is its hash, mime its
// type). Storing one the scope already has does nothing.
func (st *Store) PutImage(ctx context.Context, s Scope, id, mime string, data []byte, now time.Time) error {
	return pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		role, plan, _, err := s.access(ctx, tx, true)
		if err != nil {
			return err
		}
		if s.workspace && role == RoleViewer {
			return ErrReadOnly
		}
		if s.workspace && plan == "free" {
			return ErrPlanEnded
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2, 0))`, s.images, s.id); err != nil {
			return err
		}
		// A published article keeps the pictures it was published with.
		from := `a.workspace_id IS NULL AND a.user_id`
		if s.workspace {
			from = `a.workspace_id`
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+s.images+` i WHERE i.`+s.key+` = $1 AND i.created_at < $2
			AND NOT EXISTS (SELECT 1 FROM `+s.notes+` n WHERE n.`+s.key+` = $1 AND n.deleted_at IS NULL
				AND strpos(n.content_md, 'img:' || i.id) > 0)
			AND NOT EXISTS (SELECT 1 FROM articles a WHERE `+from+` = $1 AND i.id = ANY(a.images))`, s.id, now.Add(-orphanAfter)); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+s.images+` WHERE `+s.key+` = $1 AND id = $2)`, s.id, id).Scan(&exists); err != nil || exists {
			return err
		}
		used, err := st.imageUsage(ctx, tx, s)
		if err != nil {
			return err
		}
		if used+int64(len(data)) > s.imageRoom() {
			return ErrImageQuota
		}
		if s.workspace {
			_, err = tx.Exec(ctx, `INSERT INTO workspace_images (workspace_id, id, mime, size, data, created_at, uploaded_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, s.id, id, mime, len(data), data, now, s.userID)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO images (user_id, id, mime, size, data, created_at)
				VALUES ($1, $2, $3, $4, $5, $6)`, s.id, id, mime, len(data), data, now)
		}
		return err
	})
}

// GetImage returns an image of the scope. A viewer gets only images in
// notes they may see (zero-trust filtering, like Pull).
func (st *Store) GetImage(ctx context.Context, s Scope, id string) (string, []byte, error) {
	var mime string
	var data []byte
	err := pgx.BeginTxFunc(ctx, st.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		role, _, lens, err := s.access(ctx, tx, false)
		if err != nil {
			return err
		}
		if role == RoleViewer {
			ok, err := viewerSeesImage(ctx, tx, s, lens, id)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNoImage
			}
		}
		err = tx.QueryRow(ctx, `SELECT mime, data FROM `+s.images+` WHERE `+s.key+` = $1 AND id = $2`, s.id, id).Scan(&mime, &data)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoImage
		}
		return err
	})
	return mime, data, err
}

func viewerSeesImage(ctx context.Context, tx pgx.Tx, s Scope, lens, id string) (bool, error) {
	rows, err := tx.Query(ctx, `SELECT `+noteCols+` FROM `+s.notes+`
		WHERE `+s.key+` = $1 AND deleted_at IS NULL AND strpos(content_md, 'img:' || $2) > 0`, s.id, id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return false, err
		}
		if strings.Contains(forViewer(n, lens).ContentMD, "img:"+id) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ---------- handlers ----------

func (h *Handler) imageError(w http.ResponseWriter, sc Scope, what string, err error) {
	switch {
	case errors.Is(err, ErrNoImage):
		jsonError(w, http.StatusNotFound, "This image isn't synced.")
	case errors.Is(err, ErrImageQuota):
		msg := "Image storage is full: your plan includes " + strconv.FormatInt(sc.imageRoom()>>20, 10) +
			" MB of synced images. New images stay on this device until there's room."
		if sc.workspace {
			msg = "This workspace's image storage is full (" + strconv.Itoa(MaxScopeImageBytes>>20) + " MB). New images stay on this device."
		}
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": msg, "limit": true})
	default:
		h.storeError(w, what, err)
	}
}

func (h *Handler) handleImageCheck(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.caller(w, r, true, h.pushRL)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var in struct {
		IDs []string `json:"ids"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.IDs) == 0 || len(in.IDs) > maxImageCheck {
		jsonError(w, http.StatusBadRequest, "send between 1 and "+strconv.Itoa(maxImageCheck)+" image ids")
		return
	}
	for _, id := range in.IDs {
		if !imageIDRe.MatchString(id) {
			jsonError(w, http.StatusBadRequest, "invalid image id")
			return
		}
	}
	missing, room, err := h.store.MissingImages(r.Context(), sc, in.IDs)
	if err != nil {
		h.storeError(w, "image check", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"missing": missing, "room": room, "max_image_bytes": MaxImageBytes})
}

func (h *Handler) handleImagePut(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sc, ok := h.caller(w, r, true, h.imageRL)
	if !ok {
		return
	}
	if !imageIDRe.MatchString(id) {
		jsonError(w, http.StatusBadRequest, "invalid image id")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxImageBytes))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		jsonError(w, http.StatusRequestEntityTooLarge, "This image is too large to sync (max 2 MB).")
		return
	case err != nil || len(data) == 0:
		jsonError(w, http.StatusBadRequest, "invalid image")
		return
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != id {
		jsonError(w, http.StatusBadRequest, "The image doesn't match its id.")
		return
	}
	mime := http.DetectContentType(data)
	if !imageTypes[mime] {
		jsonError(w, http.StatusUnsupportedMediaType, "Only WebP, JPEG, PNG and GIF images sync.")
		return
	}
	if err := h.store.PutImage(r.Context(), sc, id, mime, data, h.now()); err != nil {
		h.imageError(w, sc, "image put", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (h *Handler) handleImageGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sc, ok := h.caller(w, r, false, h.imageRL)
	if !ok {
		return
	}
	if !imageIDRe.MatchString(id) {
		jsonError(w, http.StatusNotFound, "This image isn't synced.")
		return
	}
	mime, data, err := h.store.GetImage(r.Context(), sc, id)
	if err != nil {
		h.imageError(w, sc, "image get", err)
		return
	}
	WriteImage(w, mime, data)
}

// WriteImage sends stored image bytes. The type was sniffed on upload and
// the bytes can't change (the id is their hash), so browsers may keep them.
func WriteImage(w http.ResponseWriter, mime string, data []byte) {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	_, _ = w.Write(data)
}
