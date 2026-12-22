package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/db"
)

const planUsage = `Usage:
  shazydoc plan grant --email E --plan P [--period monthly|yearly|custom] [--from YYYY-MM-DD] [--until YYYY-MM-DD] [--note TEXT]
  shazydoc plan end   --email E
  shazydoc plan list  --email E

Plans: pro_individual, pro_team, enterprise. A grant starts now (or --from)
and runs one period; a grant of the same plan while one is active starts when
that one ends. --period custom needs --until. "end" stops the account's
current and upcoming plans now; its notes stay readable.

Needs DATABASE_URL (in Docker: docker exec <container> /shazydoc plan ...).
`

// planCommand is the admin CLI for subscription records. There is no
// checkout yet, so an admin records each plan here after payment.
func planCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stderr, planUsage)
		return 2
	}
	fs := flag.NewFlagSet("plan "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	email := fs.String("email", "", "account email")
	plan := fs.String("plan", "", "pro_individual, pro_team or enterprise")
	period := fs.String("period", "monthly", "monthly, yearly or custom")
	from := fs.String("from", "", "start date YYYY-MM-DD (default now)")
	until := fs.String("until", "", "end date YYYY-MM-DD (for --period custom)")
	note := fs.String("note", "", "short admin note, e.g. an invoice number")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *email == "" {
		fmt.Fprintln(stderr, "--email is required")
		return 2
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		fmt.Fprintln(stderr, "DATABASE_URL is not set")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dbURL)
	if err != nil {
		fmt.Fprintln(stderr, "database:", err)
		return 1
	}
	defer pool.Close()
	plans := billing.New(pool, planFallback()) // same rule as the server, for workspace reconcile

	fail := func(err error) int {
		if errors.Is(err, billing.ErrNoAccount) {
			fmt.Fprintf(stderr, "no account with email %s (they need to sign in once first)\n", *email)
		} else {
			fmt.Fprintln(stderr, err)
		}
		return 1
	}
	switch args[0] {
	case "grant":
		g := billing.Grant{Email: *email, Plan: *plan, Period: *period, Note: *note}
		if g.From, err = parseDay(*from); err != nil {
			return fail(fmt.Errorf("--from: %w", err))
		}
		if g.Until, err = parseDay(*until); err != nil {
			return fail(fmt.Errorf("--until: %w", err))
		}
		sub, err := plans.GrantPlan(ctx, g)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "granted %s (%s) to %s: %s → %s\n", sub.Plan, sub.Period, *email,
			sub.StartsAt.UTC().Format(time.DateTime), sub.EndsAt.UTC().Format(time.DateTime))
	case "end":
		n, err := plans.EndPlans(ctx, *email, "")
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "ended %d plan(s) for %s\n", n, *email)
	case "list":
		subs, err := plans.List(ctx, *email)
		if err != nil {
			return fail(err)
		}
		if len(subs) == 0 {
			fmt.Fprintf(stdout, "no plans recorded for %s\n", *email)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PLAN\tPERIOD\tSTARTS (UTC)\tENDS (UTC)\tSTATUS\tNOTE")
		now := time.Now()
		for _, s := range subs {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Plan, s.Period, s.StartsAt.UTC().Format(time.DateTime),
				s.EndsAt.UTC().Format(time.DateTime), s.Status(now), strings.ReplaceAll(s.Note, "\t", " "))
		}
		tw.Flush()
	default:
		fmt.Fprint(stderr, planUsage)
		return 2
	}
	return 0
}

// parseDay reads YYYY-MM-DD as midnight UTC; "" is nil.
func parseDay(v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
