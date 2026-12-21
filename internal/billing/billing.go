// Package billing decides each account's plan (M5). Payments are on hold, so
// a plan comes from a subscription an admin grants for a period (monthly,
// yearly or custom dates), or from the env allowlists that decided access
// before M5. There is no auto-debit: when a subscription ends the account is
// Free again, and its notes stay readable and exportable (graceful
// downgrade, docs/architecture/security-baseline.md §1D).
package billing

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Plans (docs/product/roadmap.md §4).
const (
	Free          = "free"
	ProIndividual = "pro_individual"
	ProTeam       = "pro_team"
	Enterprise    = "enterprise"
)

// Rank orders plans; a higher rank includes everything below it.
func Rank(plan string) int {
	switch plan {
	case ProIndividual:
		return 1
	case ProTeam:
		return 2
	case Enterprise:
		return 3
	}
	return 0
}

// Valid reports whether plan is a plan a subscription can have.
func Valid(plan string) bool { return Rank(plan) > 0 }

// Features follow from the plan.
type Features struct {
	Sync  bool `json:"sync"`  // cloud sync and personal MCP, within the plan's quota
	Share bool `json:"share"` // public share links
	Team  bool `json:"team"`  // shared workspaces with roles
}

// FeaturesOf returns what a plan includes. Every plan, Free too, has cloud
// sync and personal MCP; Free gets a small quota (QuotaOf).
func FeaturesOf(plan string) Features {
	r := Rank(plan)
	return Features{Sync: true, Share: r >= 1, Team: r >= 2}
}

// Quota is how much of cloud sync and personal MCP an account may use.
// A zero for MCPTokens or MCPCallsPerDay means no limit beyond the server's
// own. A zero Quota (Notes 0) means no cloud sync at all.
type Quota struct {
	Notes          int   `json:"notes"`             // live synced personal notes
	Bytes          int64 `json:"bytes"`             // their content in total
	Devices        int   `json:"devices"`           // signed-in browsers
	MCPTokens      int   `json:"mcp_tokens"`        // active personal AI tokens
	MCPCallsPerDay int   `json:"mcp_calls_per_day"` // personal MCP tool calls
	ImageBytes     int64 `json:"image_bytes"`       // synced personal images in total
}

// Quotas. Over a quota nothing is lost: synced notes stay readable, editable
// and deletable, only adding more waits for an upgrade.
var (
	FreeQuota = Quota{Notes: 50, Bytes: 1 << 20, Devices: 1, MCPTokens: 1, MCPCallsPerDay: 100, ImageBytes: 10 << 20}
	PaidQuota = Quota{Notes: 20_000, Bytes: 200 << 20, Devices: 3, ImageBytes: 500 << 20}
)

// QuotaOf returns a plan's quota.
func QuotaOf(plan string) Quota {
	if Rank(plan) >= 1 {
		return PaidQuota
	}
	return FreeQuota
}

// Fallback is the pre-M5 access rule from env vars, kept so existing
// deployments work unchanged:
//
//   - SYNC_ALLOWED_EMAILS: these emails get Pro Individual. Empty means
//     every signed-in account, unless RequirePlan is set.
//   - TEAM_ALLOWED_EMAILS: these emails (if they also pass the sync list)
//     get Pro Team. Empty means every account that passes the sync list,
//     unless RequirePlan is set.
//   - REQUIRE_PLAN=true: empty lists grant nothing, so only subscriptions
//     (and listed emails) decide.
type Fallback struct {
	RequirePlan bool
	Sync, Team  map[string]bool
}

// ParseEmails turns a comma-separated env value into a set.
func ParseEmails(v string) map[string]bool {
	out := map[string]bool{}
	for _, e := range strings.Split(v, ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			out[e] = true
		}
	}
	return out
}

func (f Fallback) allows(list map[string]bool, email string) bool {
	if len(list) == 0 {
		return !f.RequirePlan
	}
	return list[strings.ToLower(email)]
}

// Plan returns the plan the allowlists grant email.
func (f Fallback) Plan(email string) string {
	if !f.allows(f.Sync, email) {
		return Free
	}
	if f.allows(f.Team, email) {
		return ProTeam
	}
	return ProIndividual
}

// Effective is an account's plan right now.
type Effective struct {
	Plan     string     `json:"plan"`
	Source   string     `json:"source"` // subscription | allowlist | free
	EndsAt   *time.Time `json:"ends_at,omitempty"`
	Period   string     `json:"period,omitempty"`
	Features Features   `json:"features"`
	Quota    Quota      `json:"quota"`
	// LastEnded is when the account's latest subscription ended, if it has
	// no plan now (so the app can explain the downgrade).
	LastEnded *time.Time `json:"last_ended,omitempty"`
}

// Plans looks up subscriptions and applies the fallback.
type Plans struct {
	db       *pgxpool.Pool
	fallback Fallback
	now      func() time.Time
}

// New builds Plans.
func New(pool *pgxpool.Pool, fb Fallback) *Plans {
	return &Plans{db: pool, fallback: fb, now: time.Now}
}

// Fallback returns the allowlist rule in use.
func (p *Plans) Fallback() Fallback { return p.fallback }

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Effective returns id's plan now: the better of its best active
// subscription and the allowlist plan.
func (p *Plans) Effective(ctx context.Context, id identity.Identity) (Effective, error) {
	return p.effective(ctx, p.db, id)
}

func (p *Plans) effective(ctx context.Context, q querier, id identity.Identity) (Effective, error) {
	now := p.now()
	var e Effective
	var plan, period string
	var ends time.Time
	err := q.QueryRow(ctx, `SELECT plan, period, ends_at FROM subscriptions
		WHERE user_id = $1 AND canceled_at IS NULL AND starts_at <= $2 AND ends_at > $2
		ORDER BY CASE plan WHEN 'enterprise' THEN 3 WHEN 'pro_team' THEN 2 ELSE 1 END DESC, ends_at DESC
		LIMIT 1`, id.UserID, now).Scan(&plan, &period, &ends)
	switch {
	case err == nil:
		e = Effective{Plan: plan, Source: "subscription", Period: period, EndsAt: &ends}
	case errors.Is(err, pgx.ErrNoRows):
		e = Effective{Plan: Free, Source: "free"}
	default:
		return e, err
	}
	if fb := p.fallback.Plan(id.Email); Rank(fb) > Rank(e.Plan) {
		e = Effective{Plan: fb, Source: "allowlist"}
	}
	if e.Plan == Free {
		var last *time.Time
		err := q.QueryRow(ctx, `SELECT max(LEAST(ends_at, COALESCE(canceled_at, ends_at))) FROM subscriptions
			WHERE user_id = $1 AND starts_at <= $2`, id.UserID, now).Scan(&last)
		if err != nil {
			return e, err
		}
		e.LastEnded = last
	}
	e.Features = FeaturesOf(e.Plan)
	e.Quota = QuotaOf(e.Plan)
	return e, nil
}

// QuotaFor is id's quota now (notesync.Entitlement, mcp.Config.Quota).
func (p *Plans) QuotaFor(ctx context.Context, id identity.Identity) (Quota, error) {
	e, err := p.Effective(ctx, id)
	return e.Quota, err
}

// DeviceLimit is how many devices id may sign in on. A Free account that
// belongs to a paid shared workspace gets the paid number, so team members
// aren't held to one device by their own plan.
func (p *Plans) DeviceLimit(ctx context.Context, id identity.Identity) (int, error) {
	e, err := p.Effective(ctx, id)
	if err != nil || e.Quota.Devices >= PaidQuota.Devices {
		return e.Quota.Devices, err
	}
	var paid bool
	err = p.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = $1 AND w.plan <> 'free')`, id.UserID).Scan(&paid)
	if err != nil {
		return 0, err
	}
	if paid {
		return PaidQuota.Devices, nil
	}
	return e.Quota.Devices, nil
}

// CanSync reports whether id's plan has cloud sync (every plan does now).
func (p *Plans) CanSync(ctx context.Context, id identity.Identity) (bool, error) {
	e, err := p.Effective(ctx, id)
	return e.Features.Sync, err
}

// CanShare reports whether id may publish share links.
func (p *Plans) CanShare(ctx context.Context, id identity.Identity) (bool, error) {
	e, err := p.Effective(ctx, id)
	return e.Features.Share, err
}

// TeamPlan returns the plan a new shared workspace of id gets, or "" when
// id's plan has no shared workspaces.
func (p *Plans) TeamPlan(ctx context.Context, id identity.Identity) (string, error) {
	e, err := p.Effective(ctx, id)
	if err != nil || !e.Features.Team {
		return "", err
	}
	return e.Plan, nil
}

// ReconcileWorkspaces sets workspaces.plan from each owner's plan: the
// owner's team plan, or "free" when it ended. A free workspace is read-only
// for everyone (still readable and exportable) until the owner renews.
// ownerID "" reconciles every workspace. It returns how many changed.
func (p *Plans) ReconcileWorkspaces(ctx context.Context, ownerID string) (int, error) {
	q := `SELECT DISTINCT w.owner_id::text, u.email FROM workspaces w JOIN users u ON u.id = w.owner_id`
	args := []any{}
	if ownerID != "" {
		q += ` WHERE w.owner_id = $1`
		args = append(args, ownerID)
	}
	rows, err := p.db.Query(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	owners, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (identity.Identity, error) {
		var id identity.Identity
		err := r.Scan(&id.UserID, &id.Email)
		return id, err
	})
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, o := range owners {
		e, err := p.Effective(ctx, o)
		if err != nil {
			return changed, err
		}
		plan := Free
		if e.Features.Team {
			plan = e.Plan
		}
		tag, err := p.db.Exec(ctx, `UPDATE workspaces SET plan = $2 WHERE owner_id = $1 AND plan <> $2`, o.UserID, plan)
		if err != nil {
			return changed, err
		}
		changed += int(tag.RowsAffected())
	}
	return changed, nil
}

// RunReconcile reconciles workspace plans now and then every interval, so
// a subscription that ends downgrades its workspaces within that time.
func (p *Plans) RunReconcile(ctx context.Context, log *slog.Logger, every time.Duration) {
	for {
		if n, err := p.ReconcileWorkspaces(ctx, ""); err != nil {
			log.Error("reconcile workspace plans", "err", err)
		} else if n > 0 {
			log.Info("workspace plans updated", "workspaces", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Handler serves GET /api/billing/plan: the caller's plan, for the app's
// pricing dialog and Account drawer.
func (p *Plans) Handler(auth identity.Authenticator, log *slog.Logger) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/billing/plan", func(w http.ResponseWriter, r *http.Request) {
		id, ok := auth(w, r, false)
		if !ok {
			return
		}
		e, err := p.Effective(r.Context(), id)
		if err != nil {
			log.Error("billing plan", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong"})
			return
		}
		writeJSON(w, http.StatusOK, e)
	})
	m.HandleFunc("/api/billing/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return m
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
