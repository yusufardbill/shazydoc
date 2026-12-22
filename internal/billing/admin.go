package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
)

// Subscription is one row of subscriptions.
type Subscription struct {
	ID         string
	Email      string
	Plan       string
	Period     string
	StartsAt   time.Time
	EndsAt     time.Time
	Note       string
	CreatedAt  time.Time
	CanceledAt *time.Time
}

// Status says whether s is active, upcoming, ended or canceled at now.
func (s Subscription) Status(now time.Time) string {
	switch {
	case s.CanceledAt != nil:
		return "canceled"
	case !now.Before(s.EndsAt):
		return "ended"
	case now.Before(s.StartsAt):
		return "upcoming"
	}
	return "active"
}

// InputError is a grant that can't be recorded as asked (bad plan, period
// or dates); its text is meant for the admin.
type InputError string

func (e InputError) Error() string { return string(e) }

// ErrNoAccount means no account has the email; the person signs in once to
// create it.
var ErrNoAccount = errors.New("no account with that email yet; ask them to sign in once first")

// Grant is what an admin asks for.
type Grant struct {
	Email  string
	Plan   string
	Period string     // monthly | yearly | custom
	From   *time.Time // default: now, or right after the same plan's current period
	Until  *time.Time // required for custom
	Note   string
	// ActorID is the admin account recording it ("" from the CLI).
	ActorID string
}

// AddPeriod returns the end of one period starting at t.
func AddPeriod(t time.Time, period string) (time.Time, error) {
	switch period {
	case "monthly":
		return t.AddDate(0, 1, 0), nil
	case "yearly":
		return t.AddDate(1, 0, 0), nil
	}
	return time.Time{}, InputError("period must be monthly, yearly or custom")
}

func (p *Plans) userByEmail(ctx context.Context, tx pgx.Tx, email string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE email = $1`, strings.ToLower(strings.TrimSpace(email))).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoAccount
	}
	return id, err
}

// GrantPlan adds one period of a plan. A renewal of the same plan starts
// when the current period ends, so periods stack instead of overlapping.
func (p *Plans) GrantPlan(ctx context.Context, g Grant) (Subscription, error) {
	if !Valid(g.Plan) {
		return Subscription{}, InputError("plan must be pro_individual, pro_team or enterprise")
	}
	if g.Period == "custom" && g.Until == nil {
		return Subscription{}, InputError("a custom period needs an end date (--until)")
	}
	if len(g.Note) > 200 {
		return Subscription{}, InputError("note is too long (max. 200 characters)")
	}
	now := p.now()
	var s Subscription
	var userID string
	err := pgx.BeginFunc(ctx, p.db, func(tx pgx.Tx) error {
		var err error
		if userID, err = p.userByEmail(ctx, tx, g.Email); err != nil {
			return err
		}
		// Serialize grants per user.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
			return err
		}
		start := now
		if g.From != nil {
			start = *g.From
		} else {
			var last *time.Time
			if err := tx.QueryRow(ctx, `SELECT max(ends_at) FROM subscriptions
				WHERE user_id = $1 AND plan = $2 AND canceled_at IS NULL AND ends_at > $3`, userID, g.Plan, now).Scan(&last); err != nil {
				return err
			}
			if last != nil {
				start = *last
			}
		}
		end := time.Time{}
		if g.Until != nil {
			end = *g.Until
		} else if end, err = AddPeriod(start, g.Period); err != nil {
			return err
		}
		if !end.After(start) {
			return InputError(fmt.Sprintf("the period must end after it starts (%s)", start.Format(time.RFC3339)))
		}
		s = Subscription{Email: strings.ToLower(strings.TrimSpace(g.Email)), Plan: g.Plan, Period: g.Period, StartsAt: start, EndsAt: end, Note: g.Note}
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (user_id, plan, period, starts_at, ends_at, note)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text, created_at`,
			userID, g.Plan, g.Period, start, end, g.Note).Scan(&s.ID, &s.CreatedAt); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: g.ActorID, Action: audit.PlanGrant, TargetUserID: userID, TargetEmail: s.Email,
			Detail: map[string]any{"plan": g.Plan, "period": g.Period, "starts_at": start, "ends_at": end}})
	})
	if err != nil {
		return s, err
	}
	_, err = p.ReconcileWorkspaces(ctx, userID)
	return s, err
}

// EndPlans cancels every active and upcoming subscription of email now. The
// account drops to Free (or its allowlist plan) right away. actorID is the
// admin account doing it ("" from the CLI).
func (p *Plans) EndPlans(ctx context.Context, email, actorID string) (int, error) {
	now := p.now()
	var n int
	var userID string
	err := pgx.BeginFunc(ctx, p.db, func(tx pgx.Tx) error {
		var err error
		if userID, err = p.userByEmail(ctx, tx, email); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE subscriptions SET canceled_at = $2
			WHERE user_id = $1 AND canceled_at IS NULL AND ends_at > $2`, userID, now)
		if err != nil {
			return err
		}
		n = int(tag.RowsAffected())
		if n == 0 {
			return nil
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: actorID, Action: audit.PlanEnd, TargetUserID: userID,
			TargetEmail: strings.ToLower(strings.TrimSpace(email)), Detail: map[string]any{"subscriptions": n}})
	})
	if err != nil || n == 0 {
		return n, err
	}
	_, err = p.ReconcileWorkspaces(ctx, userID)
	return n, err
}

// List returns subscriptions, newest first: all of them, or one email's.
func (p *Plans) List(ctx context.Context, email string) ([]Subscription, error) {
	q := `SELECT s.id::text, u.email, s.plan, s.period, s.starts_at, s.ends_at, s.note, s.created_at, s.canceled_at
		FROM subscriptions s JOIN users u ON u.id = s.user_id`
	args := []any{}
	if email != "" {
		q += ` WHERE u.email = $1`
		args = append(args, strings.ToLower(strings.TrimSpace(email)))
	}
	q += ` ORDER BY s.created_at DESC LIMIT 500`
	rows, err := p.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Subscription, error) {
		var s Subscription
		err := r.Scan(&s.ID, &s.Email, &s.Plan, &s.Period, &s.StartsAt, &s.EndsAt, &s.Note, &s.CreatedAt, &s.CanceledAt)
		return s, err
	})
}
