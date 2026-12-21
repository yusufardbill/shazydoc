package mcp

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The daily cap on personal MCP tool calls counts per UTC day, so every
// account's count resets at 00:00 UTC.

// utcDay returns the UTC day of t and when the next one starts.
func utcDay(t time.Time) (day, next time.Time) {
	t = t.UTC()
	day = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return day, day.AddDate(0, 0, 1)
}

// takeCall counts one tool call for userID today. It reports false, and
// counts nothing, when limit calls were already made today.
func (h *Handler) takeCall(ctx context.Context, userID string, limit int, now time.Time) (bool, error) {
	day, _ := utcDay(now)
	var calls int
	err := h.db.QueryRow(ctx, `
		INSERT INTO mcp_daily_calls (user_id, day, calls) VALUES ($1, $2, 1)
		ON CONFLICT (user_id, day) DO UPDATE SET calls = mcp_daily_calls.calls + 1
			WHERE mcp_daily_calls.calls < $3
		RETURNING calls`, userID, day, limit).Scan(&calls)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if calls == 1 {
		// First call of the day: earlier days are no longer needed.
		if _, err := h.db.Exec(ctx, `DELETE FROM mcp_daily_calls WHERE user_id = $1 AND day < $2`, userID, day); err != nil {
			h.cfg.Log.Warn("mcp daily calls cleanup", "err", err)
		}
	}
	return true, nil
}

// callsToday returns how many tool calls userID made today.
func (h *Handler) callsToday(ctx context.Context, userID string, now time.Time) (int, error) {
	day, _ := utcDay(now)
	var calls int
	err := h.db.QueryRow(ctx, `SELECT calls FROM mcp_daily_calls WHERE user_id = $1 AND day = $2`, userID, day).Scan(&calls)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return calls, err
}
