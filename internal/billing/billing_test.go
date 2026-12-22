package billing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/testdb"
)

func TestFallback(t *testing.T) {
	open := Fallback{}
	if open.Plan("a@x.io") != ProTeam {
		t.Fatal("empty lists without REQUIRE_PLAN keep the pre-M5 behaviour: everyone")
	}
	strict := Fallback{RequirePlan: true}
	if strict.Plan("a@x.io") != Free {
		t.Fatal("REQUIRE_PLAN with empty lists grants nothing")
	}
	lists := Fallback{RequirePlan: true, Sync: ParseEmails("A@x.io, b@x.io"), Team: ParseEmails("a@x.io")}
	for email, want := range map[string]string{"a@x.io": ProTeam, "b@x.io": ProIndividual, "c@x.io": Free} {
		if got := lists.Plan(email); got != want {
			t.Errorf("%s: %s, want %s", email, got, want)
		}
	}
	// Without REQUIRE_PLAN an empty team list still means "everyone with sync".
	syncOnly := Fallback{Sync: ParseEmails("b@x.io")}
	if syncOnly.Plan("b@x.io") != ProTeam || syncOnly.Plan("c@x.io") != Free {
		t.Fatal("sync list only")
	}
	if f := FeaturesOf(ProIndividual); !f.Sync || !f.Share || f.Team {
		t.Fatalf("pro individual: %+v", f)
	}
	if f := FeaturesOf(Free); !f.Sync || f.Share || f.Team {
		t.Fatalf("free: %+v", f)
	}
}

func TestAddPeriod(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	if e, _ := AddPeriod(jan31, "yearly"); !e.Equal(time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(e)
	}
	if _, err := AddPeriod(jan31, "weekly"); err == nil {
		t.Fatal("weekly accepted")
	}
}

func TestPlans(t *testing.T) {
	pool := testdb.Open(t, "billing_test")
	ctx := context.Background()
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	p := New(pool, Fallback{RequirePlan: true, Sync: ParseEmails("listed@x.io")})
	p.now = func() time.Time { return now }

	alice := identity.Identity{UserID: testdb.User(t, pool, "alice@x.io"), Email: "alice@x.io"}
	listed := identity.Identity{UserID: testdb.User(t, pool, "listed@x.io"), Email: "listed@x.io"}

	if _, err := p.GrantPlan(ctx, Grant{Email: "nobody@x.io", Plan: ProIndividual, Period: "monthly"}); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("unknown email: %v", err)
	}
	if _, err := p.GrantPlan(ctx, Grant{Email: "alice@x.io", Plan: "gold", Period: "monthly"}); err == nil {
		t.Fatal("bad plan accepted")
	}
	if _, err := p.GrantPlan(ctx, Grant{Email: "alice@x.io", Plan: ProTeam, Period: "custom"}); err == nil {
		t.Fatal("custom without until accepted")
	}

	e, err := p.Effective(ctx, alice)
	if err != nil || e.Plan != Free || e.Source != "free" || e.LastEnded != nil {
		t.Fatalf("new account: %+v %v", e, err)
	}
	if !e.Features.Sync || e.Quota != FreeQuota {
		t.Fatalf("free gets sync with the free quota: %+v", e)
	}
	if n, err := p.DeviceLimit(ctx, alice); err != nil || n != 1 {
		t.Fatalf("free device limit: %d %v", n, err)
	}
	if q, _ := p.QuotaFor(ctx, listed); q != PaidQuota {
		t.Fatalf("paid quota: %+v", q)
	}
	e, _ = p.Effective(ctx, listed)
	if e.Plan != ProIndividual || e.Source != "allowlist" {
		t.Fatalf("allowlist: %+v", e)
	}

	// Alice gets Pro Team and makes a team workspace.
	s1, err := p.GrantPlan(ctx, Grant{Email: "Alice@x.io ", Plan: ProTeam, Period: "monthly", Note: "INV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !s1.StartsAt.Equal(now) || !s1.EndsAt.Equal(now.AddDate(0, 1, 0)) {
		t.Fatalf("period: %+v", s1)
	}
	// A renewal stacks after the current period.
	s2, err := p.GrantPlan(ctx, Grant{Email: "alice@x.io", Plan: ProTeam, Period: "monthly"})
	if err != nil || !s2.StartsAt.Equal(s1.EndsAt) {
		t.Fatalf("stacked: %+v %v", s2, err)
	}
	if plan, _ := p.TeamPlan(ctx, alice); plan != ProTeam {
		t.Fatalf("team plan: %q", plan)
	}
	if plan, _ := p.TeamPlan(ctx, listed); plan != "" {
		t.Fatalf("pro individual has no team plan: %q", plan)
	}
	var wsID string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ('Team', $1, 'pro_team') RETURNING id::text`, alice.UserID).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	// A Free member of a paid workspace gets the paid number of devices.
	bob := identity.Identity{UserID: testdb.User(t, pool, "bob@x.io"), Email: "bob@x.io"}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'viewer')`, wsID, bob.UserID); err != nil {
		t.Fatal(err)
	}
	if n, _ := p.DeviceLimit(ctx, bob); n != PaidQuota.Devices {
		t.Fatalf("team member devices: %d", n)
	}

	// Time passes beyond both periods: reconcile makes the workspace free.
	now = s2.EndsAt.Add(time.Minute)
	e, _ = p.Effective(ctx, alice)
	if e.Plan != Free || e.LastEnded == nil || !e.LastEnded.Equal(s2.EndsAt) {
		t.Fatalf("after expiry: %+v", e)
	}
	if n, err := p.ReconcileWorkspaces(ctx, ""); err != nil || n != 1 {
		t.Fatalf("reconcile: %d %v", n, err)
	}
	var plan string
	_ = pool.QueryRow(ctx, `SELECT plan FROM workspaces WHERE id = $1`, wsID).Scan(&plan)
	if plan != Free {
		t.Fatalf("workspace plan after expiry: %s", plan)
	}

	// Enterprise grant brings it back (enterprise outranks).
	if _, err := p.GrantPlan(ctx, Grant{Email: "alice@x.io", Plan: Enterprise, Period: "yearly"}); err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT plan FROM workspaces WHERE id = $1`, wsID).Scan(&plan)
	if plan != Enterprise {
		t.Fatalf("workspace plan after grant: %s", plan)
	}

	// End cancels it now.
	if n, err := p.EndPlans(ctx, "alice@x.io", ""); err != nil || n != 1 {
		t.Fatalf("end: %d %v", n, err)
	}
	_ = pool.QueryRow(ctx, `SELECT plan FROM workspaces WHERE id = $1`, wsID).Scan(&plan)
	if e, _ := p.Effective(ctx, alice); e.Plan != Free || plan != Free {
		t.Fatalf("after end: %+v, workspace %s", e, plan)
	}
	subs, err := p.List(ctx, "alice@x.io")
	if err != nil || len(subs) != 3 || subs[0].Status(now) != "canceled" || subs[2].Note != "INV-1" {
		t.Fatalf("list: %+v %v", subs, err)
	}
	var audits int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE target_user_id = $1 AND action LIKE 'plan.%'`, alice.UserID).Scan(&audits)
	if audits != 4 {
		t.Fatalf("audit rows: %d", audits)
	}

	// The endpoint answers the caller's plan.
	auth := func(w http.ResponseWriter, r *http.Request, _ bool) (identity.Identity, bool) { return listed, true }
	srv := httptest.NewServer(p.Handler(auth, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/billing/plan")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got Effective
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || got.Plan != ProIndividual || !got.Features.Share {
		t.Fatalf("endpoint: %+v %v", got, err)
	}
}
