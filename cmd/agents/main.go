// Command agents runs the three daily workflow agents.
//
//	go run ./cmd/agents run                 # run whatever is due (what GitHub Actions does)
//	go run ./cmd/agents run -agent email    # one agent
//	go run ./cmd/agents run -force          # ignore the schedule
//	go run ./cmd/agents auth                # one-time Google sign-in, prints refresh token
//	go run ./cmd/agents approvals           # list actions waiting for you
//	go run ./cmd/agents approve <id>        # approve one
//	go run ./cmd/agents reject <id>         # reject one
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"dailyagents/internal/agents"
	"dailyagents/internal/agents/calendar"
	"dailyagents/internal/agents/email"
	"dailyagents/internal/agents/social"
	"dailyagents/internal/approvals"
	"dailyagents/internal/config"
	"dailyagents/internal/guard"
	"dailyagents/internal/gws"
	"dailyagents/internal/llm"
	"dailyagents/internal/state"
)

type agentDef struct {
	name  string
	every time.Duration // minimum gap between runs, to keep API cost down
	run   func(context.Context, agents.Deps) error
}

var all = []agentDef{
	{"email", 25 * time.Minute, email.Run},
	{"calendar", 3 * time.Hour, calendar.Run},
	{"social", 20 * time.Hour, social.Run},
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cfg := config.Load()
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(ctx, cfg, os.Args[2:])
	case "auth":
		err = cmdAuth(ctx, cfg)
	case "markoldread", "undo-markoldread":
		err = cmdMarkOldRead(ctx, cfg, os.Args[1] == "undo-markoldread")
	case "backlog":
		err = cmdBacklog(ctx, cfg, os.Args[2:])
	case "stats":
		err = cmdStats(ctx, cfg)
	case "retriage":
		err = cmdRetriage(ctx, cfg)
	case "approvals":
		err = cmdApprovals(cfg)
	case "approve", "reject":
		if len(os.Args) < 3 {
			err = errors.New("usage: agents " + os.Args[1] + " <id>")
			break
		}
		err = cmdDecide(cfg, os.Args[2], os.Args[1] == "approve")
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println("usage: agents run [-agent all|email|calendar|social] [-force] | retriage | auth | approvals | approve <id> | reject <id>")
}

func cmdRun(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	only := fs.String("agent", "all", "which agent to run")
	force := fs.Bool("force", false, "ignore the schedule")
	fs.Parse(args)

	if err := cfg.RequireGoogle(); err != nil {
		return err
	}
	loc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return fmt.Errorf("TIME_ZONE: %w", err)
	}
	st, err := state.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	q, err := guard.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	// One Google client per connected Gmail. Tasks live in the primary account.
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	var accts []agents.Account
	for _, a := range cfg.Accounts {
		accts = append(accts, agents.Account{Email: a.Email, HTTP: gws.HTTPClient(ctx, oc, a.RefreshToken)})
	}
	hc := gws.HTTPClient(ctx, oc, cfg.Primary().RefreshToken)
	tw, err := gws.NewTaskWriter(ctx, hc, cfg.TaskListName, cfg.DryRun)
	if err != nil {
		return err
	}
	d := agents.Deps{Cfg: cfg, LLM: llm.New(llm.Provider(cfg.Provider), cfg.LLMKey(), cfg.MaxTokensPerRun),
		Guard: q, State: st, Accounts: accts, Tasks: tw, Loc: loc}
	fmt.Printf("accounts: %d connected, tasks go to %s\n", len(accts), cfg.Primary().Email)

	if cfg.DryRun {
		fmt.Println("DRY_RUN is on: no labels or tasks will be written. Set DRY_RUN=false when ready.")
	}
	var failed []string
	for _, a := range all {
		if *only != "all" && *only != a.name {
			continue
		}
		if !*force && !st.Due(a.name, a.every) {
			continue
		}
		fmt.Printf("--- %s ---\n", a.name)
		if err := a.run(ctx, d); err != nil {
			fmt.Fprintf(os.Stderr, "%s failed: %v\n", a.name, err)
			failed = append(failed, a.name)
			if errors.Is(err, llm.ErrBudget) {
				break
			}
			continue // one failing agent does not stop the others
		}
		st.MarkRun(a.name)
	}
	// Phone approvals: post new requests to Google Tasks, read your ticks.
	aw, err := gws.NewTaskWriter(ctx, hc, cfg.ApprovalList, cfg.DryRun)
	if err != nil {
		return err
	}
	res, err := approvals.Sync(q, aw, cfg.DryRun)
	if err != nil {
		fmt.Fprintln(os.Stderr, "approvals:", err)
	} else if res.Posted+res.Approved+res.Rejected > 0 {
		fmt.Printf("approvals: %d sent to your phone, %d approved, %d rejected\n", res.Posted, res.Approved, res.Rejected)
	}
	for _, e := range q.ExecuteApproved() {
		fmt.Fprintln(os.Stderr, "approved action failed:", e)
	}
	if n := len(q.List(guard.Pending)); n > 0 {
		fmt.Printf("%d action(s) waiting for your approval: tick them in the %q list in Google Tasks\n", n, cfg.ApprovalList)
	}
	fmt.Printf("%s tokens used this run: %d / %d\n", cfg.Provider, d.LLM.Used(), cfg.MaxTokensPerRun)

	if err := st.Save(); err != nil {
		return err
	}
	if err := q.Save(); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("agents failed: %v", failed)
	}
	return nil
}

// cmdRetriage clears the agent's labels from the last 3 days of mail so the
// next run sorts it again with the newest rules.
func cmdRetriage(ctx context.Context, cfg config.Config) error {
	if err := cfg.RequireGoogle(); err != nil {
		return err
	}
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	for _, a := range cfg.Accounts {
		n, err := email.ResetAccount(ctx, agents.Account{Email: a.Email, HTTP: gws.HTTPClient(ctx, oc, a.RefreshToken)}, 3)
		if err != nil {
			fmt.Printf("%s: %v\n", a.Email, err)
			continue
		}
		fmt.Printf("%s: %d emails will be sorted again on the next run\n", a.Email, n)
	}
	return nil
}

func cmdAuth(ctx context.Context, cfg config.Config) error {
	if cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" {
		return errors.New("set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET in .env first (see docs/SETUP.md)")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	rt, err := gws.Login(ctx, oc)
	if err != nil {
		return err
	}
	email, err := gws.WhoAmI(ctx, gws.HTTPClient(ctx, oc, rt))
	if err != nil {
		return fmt.Errorf("signed in, but could not read the address: %w", err)
	}
	fmt.Println("\nSuccess, connected " + email + ". Add this to GOOGLE_ACCOUNTS in .env (setup.ps1 does it for you):")
	fmt.Println("GOOGLE_ACCOUNT=" + email + "=" + rt)
	return nil
}

func cmdApprovals(cfg config.Config) error {
	q, err := guard.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	items := q.List(guard.Pending, guard.Approved)
	if len(items) == 0 {
		fmt.Println("nothing waiting for approval")
		return nil
	}
	for _, a := range items {
		fmt.Printf("%s  %-9s %-13s %-7s %s\n", a.ID, a.Status, a.Kind, a.Agent, a.Summary)
	}
	return nil
}

func cmdDecide(cfg config.Config, id string, approve bool) error {
	q, err := guard.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	a, err := q.Decide(id, approve)
	if err != nil {
		return err
	}
	fmt.Printf("%s is now %s: %s\n", a.ID, a.Status, a.Summary)
	return q.Save()
}
