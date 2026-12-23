package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The CLI's pull reads every document with the same number of queries,
// however many there are, and developers still get the editable lens view.
func TestDocsPullQueryCount(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner := e.user("o@x.test")
	var ws string
	if err := e.pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Shop', $1, 'pro_team') RETURNING id::text`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, lens) VALUES ($1, $2, 'owner', 'backend')`, ws, owner); err != nil {
		t.Fatal(err)
	}
	code, out := e.scopedToken(owner, ws, "developer")
	if code != http.StatusCreated {
		t.Fatalf("token: %d %v", code, out)
	}
	pull := func(want int) int64 {
		t.Helper()
		before := e.pool.Stat().AcquireCount()
		req, _ := http.NewRequest(http.MethodGet, e.ai.URL+"/api/ai/docs", nil)
		req.Header.Set("Authorization", "Bearer "+out["secret"].(string))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var r struct {
			Docs []struct {
				Content string `json:"content_md"`
			} `json:"docs"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || len(r.Docs) != want {
			t.Fatalf("pull: %d, %d docs, %v", resp.StatusCode, len(r.Docs), err)
		}
		for _, d := range r.Docs {
			if !strings.Contains(d.Content, "shazydoc:hidden-block") || strings.Contains(d.Content, "spinner") || !strings.Contains(d.Content, "rotation") {
				t.Fatalf("not the lens view: %q", d.Content)
			}
		}
		return e.pool.Stat().AcquireCount() - before
	}
	add := func(from, to int) {
		for i := from; i < to; i++ {
			e.note(owner, fmt.Sprintf("doc-%06d", i), "Doc", checkout, &ws, false, false)
		}
	}
	add(0, 2)
	few := pull(2)
	add(2, 22)
	if many := pull(22); many != few {
		t.Fatalf("22 documents took %d queries, 2 took %d", many, few)
	}
}
