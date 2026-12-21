package mcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/notesync"
)

// Write tools, offered only to a personal "write" token. They create notes
// and replace a note's content. Nothing here deletes, trashes or pins a
// note, and every edit keeps the replaced version in note history.

// maxWriteBytes is the most content one call can write; the request itself
// is capped at maxRequestBytes.
const maxWriteBytes = maxRequestBytes - 4<<10

// historyReasonAI marks history entries an MCP edit replaced.
const historyReasonAI = "ai_edit"

var writeTool = map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false}

var writeTools = []map[string]any{
	{
		"name":  "create_doc",
		"title": "Create a note",
		"description": "Create a new note in the user's own Shazydoc notes. The content is Markdown; " +
			"the first heading or line becomes the title. Returns the new note's id.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"content": map[string]any{"type": "string", "minLength": 1, "description": "The note as Markdown."},
			},
			"required":             []string{"content"},
			"additionalProperties": false,
		},
		"annotations": writeTool,
	},
	{
		"name":  "update_doc",
		"title": "Edit a note",
		"description": "Replace the whole content of one of the user's own notes with new Markdown. " +
			"Read it with get_doc first and keep what you aren't changing. The previous version is kept in the note's history. " +
			"Can't delete, trash or pin notes.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string", "description": "The note id."},
				"content": map[string]any{"type": "string", "minLength": 1, "description": "The note's new content as Markdown."},
			},
			"required":             []string{"id", "content"},
			"additionalProperties": false,
		},
		"annotations": writeTool,
	},
}

// checkContent returns a message for content a tool won't write.
func checkContent(s string) string {
	switch {
	case strings.TrimSpace(s) == "":
		return "The content is empty. To remove a note, delete it in Shazydoc."
	case len(s) > maxWriteBytes:
		return fmt.Sprintf("The content is too long for one call (max %d KB).", maxWriteBytes>>10)
	case !utf8.ValidString(s) || strings.ContainsRune(s, 0):
		return "The content has invalid characters."
	}
	return ""
}

func newNoteID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (h *Handler) push(ctx context.Context, o tokenOwner, c notesync.Change) (notesync.Result, error) {
	res, err := h.notes.Push(ctx, notesync.Personal(o.User.UserID).WithQuota(o.quota), []notesync.Change{c}, h.now())
	if err != nil {
		return notesync.Result{}, err
	}
	if len(res) != 1 {
		return notesync.Result{}, errors.New("push returned no result")
	}
	return res[0], nil
}

func (h *Handler) createDoc(ctx context.Context, o tokenOwner, raw json.RawMessage) (toolResult, error) {
	var a struct {
		Content string `json:"content"`
	}
	if err := strictArgs(raw, &a); err != nil {
		return toolResult{}, err
	}
	if msg := checkContent(a.Content); msg != "" {
		return toolError(msg), nil
	}
	now := h.now().UTC()
	title, snippet := core.DeriveMeta(a.Content)
	id := newNoteID()
	r, err := h.push(ctx, o, notesync.Change{Note: notesync.Note{
		ID: id, Title: title, Snippet: snippet, ContentMD: a.Content,
		UpdatedAt: notesync.Time{Time: now}, Version: 1,
	}})
	if err != nil {
		return toolResult{}, err
	}
	if r.Status != notesync.Applied {
		return toolError(r.Error), nil
	}
	return textResult(fmt.Sprintf("Created note %s. It shows up in Shazydoc on the user's devices after their next sync.", id)), nil
}

func (h *Handler) updateDoc(ctx context.Context, o tokenOwner, raw json.RawMessage) (toolResult, error) {
	var a struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if err := strictArgs(raw, &a); err != nil {
		return toolResult{}, err
	}
	if !noteIDRe.MatchString(a.ID) {
		return toolError("No note with that id."), nil
	}
	if msg := checkContent(a.Content); msg != "" {
		return toolError(msg), nil
	}
	var cur struct {
		content string
		pinned  bool
		version int
	}
	err := h.db.QueryRow(ctx, `SELECT content_md, is_pinned, version FROM notes WHERE `+ownLiveNotes+` AND id = $2`,
		o.User.UserID, a.ID).Scan(&cur.content, &cur.pinned, &cur.version)
	if errors.Is(err, pgx.ErrNoRows) {
		return toolError("No note with that id."), nil
	}
	if err != nil {
		return toolResult{}, err
	}
	if len(cur.content) > maxDocBytes {
		// get_doc shows only the first part of such a note, so an edit
		// would drop the rest.
		return toolError(fmt.Sprintf("This note is over %d KB, so it can't be edited here. Edit it in Shazydoc.", maxDocBytes>>10)), nil
	}
	if a.Content == cur.content {
		return textResult("No changes: the content is the same as the saved note."), nil
	}
	now := h.now().UTC()
	title, snippet := core.DeriveMeta(a.Content)
	r, err := h.push(ctx, o, notesync.Change{
		Note: notesync.Note{ID: a.ID, Title: title, Snippet: snippet, ContentMD: a.Content, IsPinned: cur.pinned,
			UpdatedAt: notesync.Time{Time: now}, Version: cur.version + 1},
		BaseVersion: cur.version, RequireBase: true, HistoryReason: historyReasonAI,
	})
	if err != nil {
		return toolResult{}, err
	}
	if r.Status != notesync.Applied {
		return toolError(r.Error), nil
	}
	return textResult(fmt.Sprintf("Saved note %s. The previous version is in the note's history in Shazydoc.", a.ID)), nil
}
