package mcp

import (
	"context"
	"net/http"
	"testing"
)

// Accepting an AI proposal keeps the text it replaced, marked as an AI edit.
func TestAcceptedProposalKeepsHistory(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner := e.user("o@x.test")
	var ws, id string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Shop', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws, owner); err != nil {
		t.Fatal(err)
	}
	e.note(owner, "doc-plan0001", "Plan", "# Plan\nold text", &ws, false, false)
	if err := e.pool.QueryRow(ctx, `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, content_md, author_type)
		VALUES ($1, 'doc-plan0001', 'update', 1, E'# Plan\nnew text', 'ai-agent') RETURNING id::text`, ws).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code, b := e.aiAPI(owner, http.MethodPost, "/api/review/"+ws+"/"+id+"/accept", nil); code != http.StatusOK {
		t.Fatalf("accept: %d %s", code, b)
	}
	var old, reason string
	if err := e.pool.QueryRow(ctx, `SELECT content_md, reason FROM workspace_note_history WHERE workspace_id = $1 AND note_id = 'doc-plan0001'`, ws).Scan(&old, &reason); err != nil {
		t.Fatalf("history: %v", err)
	}
	if old != "# Plan\nold text" || reason != "ai_edit" {
		t.Fatalf("history: %q %q", old, reason)
	}
}
