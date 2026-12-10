package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
	"dailyagents/internal/agents/email"
	"dailyagents/internal/config"
	"dailyagents/internal/gws"
	"dailyagents/internal/llm"
)

// cmdStats prints how many emails are unread in each inbox, and how many of
// those the agent already sorted. Read-only.
func cmdStats(ctx context.Context, cfg config.Config) error {
	if err := cfg.RequireGoogle(); err != nil {
		return err
	}
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	queries := []struct{ name, q string }{
		{"unread in inbox", "in:inbox is:unread"},
		{"  of those, last 3 days", "in:inbox is:unread newer_than:3d"},
		{"  of those, sorted by agent", "in:inbox is:unread label:AI-Triaged"},
		{"sorted by agent (all)", "label:AI-Triaged"},
	}
	for _, a := range cfg.Accounts {
		svc, err := gmail.NewService(ctx, option.WithHTTPClient(gws.HTTPClient(ctx, oc, a.RefreshToken)))
		if err != nil {
			return err
		}
		fmt.Println(a.Email)
		for _, q := range queries {
			n, err := count(ctx, svc, q.q)
			if err != nil {
				fmt.Printf("  %-30s error: %v\n", q.name, err)
				continue
			}
			fmt.Printf("  %-30s %d\n", q.name, n)
		}
	}
	return nil
}

// count returns the exact number of messages matching a Gmail search.
func count(ctx context.Context, svc *gmail.Service, q string) (int, error) {
	n := 0
	err := svc.Users.Messages.List("me").Q(q).MaxResults(500).Pages(ctx, func(p *gmail.ListMessagesResponse) error {
		n += len(p.Messages)
		return nil
	})
	return n, err
}

// cmdMarkOldRead marks unread inbox mail older than 3 days as read in every
// account (no AI). undo puts it all back to unread.
func cmdMarkOldRead(ctx context.Context, cfg config.Config, undo bool) error {
	if err := cfg.RequireGoogle(); err != nil {
		return err
	}
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	for _, a := range cfg.Accounts {
		n, err := email.MarkOldRead(ctx, agents.Account{Email: a.Email, HTTP: gws.HTTPClient(ctx, oc, a.RefreshToken)}, 3, undo)
		verb := "marked read"
		if undo {
			verb = "put back to unread"
		}
		if err != nil {
			fmt.Printf("%s: %d %s, then error: %v\n", a.Email, n, verb, err)
			continue
		}
		fmt.Printf("%s: %d emails %s\n", a.Email, n, verb)
	}
	return nil
}

// cmdBacklog sorts old unread mail in every account. Safe to stop and rerun.
func cmdBacklog(ctx context.Context, cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("backlog", flag.ExitOnError)
	max := fs.Int("max", 0, "most emails per account this run (0 = all)")
	recheck := fs.String("recheck-urgent-before", "", "YYYY/MM/DD: first undo urgent labels from an earlier run on mail before this date")
	fs.Parse(args)
	if err := cfg.RequireGoogle(); err != nil {
		return err
	}
	loc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return err
	}
	oc := gws.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret)
	var accts []agents.Account
	for _, a := range cfg.Accounts {
		accts = append(accts, agents.Account{Email: a.Email, HTTP: gws.HTTPClient(ctx, oc, a.RefreshToken)})
	}
	if *recheck != "" {
		for _, a := range accts {
			n, err := email.RecheckUrgent(ctx, a, *recheck)
			fmt.Printf("%s: %d old urgent emails will be checked again (%v)\n", a.Email, n, err)
		}
	}
	// The list of missed emails goes to Google Tasks in the main account.
	primary := gws.HTTPClient(ctx, oc, cfg.Primary().RefreshToken)
	tw, err := gws.NewTaskWriter(ctx, primary, "AI Missed Emails", cfg.DryRun)
	if err != nil {
		return err
	}
	// A big one-time job gets its own, larger token budget (still free tier).
	d := agents.Deps{Cfg: cfg, LLM: llm.New(llm.Provider(cfg.Provider), cfg.LLMKey(), 3_000_000), Accounts: accts, Tasks: tw, Loc: loc}
	err = email.RunBacklog(ctx, d, *max)
	fmt.Printf("%s tokens used: %d\n", cfg.Provider, d.LLM.Used())
	return err
}
