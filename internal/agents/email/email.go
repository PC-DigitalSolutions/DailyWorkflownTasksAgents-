// Package email is Agent 1: inbox triage. It scores new mail for urgency,
// labels it in Gmail, and turns anything that needs a human into a Google Task.
// It never sends, archives or deletes mail. Sending replies will come later,
// and only through the guard approval queue.
package email

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strings"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
	"dailyagents/internal/gws"
)

type triage struct {
	ID         string `json:"id"`
	Urgency    int    `json:"urgency"`  // 1 (ignore) .. 5 (today, critical)
	Category   string `json:"category"` // one of categories (labels.go)
	Summary    string `json:"summary"`
	NeedsReply bool   `json:"needs_reply"`
	Tasks      []struct {
		Title string `json:"title"`
		Due   string `json:"due"` // YYYY-MM-DD or ""
	} `json:"human_tasks"`
}

type mail struct {
	Key, ID, From, Subject, Date, Snippet string
	Acct                                  *inbox
}

// inbox is one connected Gmail account during a run.
type inbox struct {
	email  string
	svc    *gmail.Service
	labels map[string]string
}

func Run(ctx context.Context, d agents.Deps) error {
	// 1. Collect new mail from every account.
	var mails []mail
	for _, a := range d.Accounts {
		got, err := collect(ctx, d, a)
		if err != nil {
			// One broken account should not stop the others.
			fmt.Printf("email: %s skipped: %v\n", a.Email, err)
			continue
		}
		mails = append(mails, got...)
	}
	if len(mails) == 0 {
		fmt.Println("email: no new mail in any account")
		return nil // no AI call, no cost
	}

	// 2. Ask the AI in batches. Big batches get their answer cut off, small
	// ones waste free-tier requests; 10 emails per call is a good middle.
	results, err := triageAll(ctx, d, mails, 10)
	if err != nil {
		return err
	}

	// 3. Label each email in its own account and add to-dos to Google Tasks.
	byKey := map[string]mail{}
	for _, m := range mails {
		byKey[m.Key] = m
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Urgency > results[j].Urgency })
	fmt.Printf("email: sorting %d new emails\n", len(results))
	for _, r := range results {
		m, ok := byKey[r.ID]
		if !ok {
			continue // ignore ids the model invented
		}
		if d.Cfg.Verbose { // off on GitHub, where logs of a public repo are public
			fmt.Printf("email: [%d] %-10s %-28s %s — %s\n", r.Urgency, r.Category, m.Acct.email, m.Subject, r.Summary)
		}

		if !d.Cfg.DryRun {
			// All reversible: labels, a star, and marking as read. Never archives or deletes.
			if _, err := m.Acct.svc.Users.Messages.Modify("me", m.ID, changes(m.Acct.labels, r, d.Cfg.MarkRead)).Do(); err != nil {
				return fmt.Errorf("gmail label (%s): %w", m.Acct.email, err)
			}
		}

		link := "https://mail.google.com/mail/?authuser=" + url.QueryEscape(m.Acct.email) + "#all/" + m.ID
		where := "[" + m.Acct.email + "] "
		for _, t := range r.Tasks {
			if _, err := d.Tasks.Add(t.Title, where+r.Summary+"\n"+link, gws.ParseDate(t.Due)); err != nil {
				return err
			}
		}
		if r.NeedsReply && r.Urgency >= 4 {
			if _, err := d.Tasks.Add("Reply: "+m.Subject, where+"From "+m.From+"\n"+r.Summary+"\n"+link, d.Today()); err != nil {
				return err
			}
		}
	}
	return nil
}

// changes says what to do to one email in Gmail: add the triaged marker, a
// category label and an urgency label, star urgent mail, and mark it read.
func changes(labels map[string]string, r triage, markRead bool) *gmail.ModifyMessageRequest {
	req := &gmail.ModifyMessageRequest{}
	add := func(name string) {
		if id := labels[name]; id != "" {
			req.AddLabelIds = append(req.AddLabelIds, id)
		}
	}
	add(labelTriaged)
	add(categoryLabel(r.Category))
	switch {
	case r.Urgency >= 4:
		add(labelUrgent)
		req.AddLabelIds = append(req.AddLabelIds, "STARRED") // urgent mail stays easy to spot after it is read
	case r.Urgency <= 2:
		add(labelLater)
	}
	if markRead {
		req.RemoveLabelIds = []string{"UNREAD"}
	}
	return req
}

var triagePrompt = `You triage email for a busy recent graduate who is starting a business
and has several Gmail accounts (personal and business).
Urgency: 5 = must act today (client, money, deadline, boss, school), 4 = this week,
3 = normal, 2 = low, 1 = promo/newsletter/noise.
Google security alerts that only say "Daily Agents" was granted access or
accessed the account are expected (this assistant): urgency 1.
summary: at most 12 words.
category: exactly one of ` + strings.Join(categories, ", ") + `.
Business = PC Digital Solutions clients and company mail; Work = jobs, gigs, employers.
human_tasks: only concrete actions the person must do themselves, phrased as a
short imperative ("Send invoice to Acme"), with a due date if the email gives one.
Usually empty.
Return {"results":[{"id","urgency","category","summary","needs_reply","human_tasks":[{"title","due"}]}]}
with exactly one result per email id.
`

// triageAll sends mails to the AI in batches of size n and returns all results
// with each id mapped back to the email's full key.
func triageAll(ctx context.Context, d agents.Deps, mails []mail, n int) ([]triage, error) {
	var all []triage
	for start := 0; start < len(mails); start += n {
		batch := mails[start:min(start+n, len(mails))]

		// Short ids like "e3" keep the answer small; we map them back below.
		var sb strings.Builder
		for i, m := range batch {
			fmt.Fprintf(&sb, "<email id=\"e%d\" account=%q>\nFrom: %s\nSubject: %s\nDate: %s\nPreview: %s\n</email>\n",
				i, m.Acct.email, m.From, m.Subject, m.Date, m.Snippet)
		}
		var out struct {
			Results []triage `json:"results"`
		}
		if err := d.LLM.JSON(ctx, d.Cfg.TriageModel, triagePrompt+agents.UntrustedNote, sb.String(), 8000, &out); err != nil {
			return all, fmt.Errorf("emails %d-%d: %w", start+1, start+len(batch), err)
		}
		for _, r := range out.Results {
			var i int
			if _, err := fmt.Sscanf(r.ID, "e%d", &i); err != nil || i < 0 || i >= len(batch) {
				continue // ignore ids the model invented
			}
			r.ID = batch[i].Key
			all = append(all, r)
		}
	}
	return all, nil
}

// collect reads new, untriaged inbox mail (headers and preview only) from one account.
func collect(ctx context.Context, d agents.Deps, a agents.Account) ([]mail, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return nil, err
	}
	q := "in:inbox is:unread newer_than:3d -label:" + labelTriaged
	list, err := svc.Users.Messages.List("me").Q(q).MaxResults(int64(d.Cfg.MaxEmailsPerRun)).Do()
	if err != nil {
		return nil, fmt.Errorf("gmail list: %w", err)
	}
	if len(list.Messages) == 0 {
		return nil, nil
	}
	labels, err := ensureLabels(svc, d.Cfg.DryRun, allLabelNames()...)
	if err != nil {
		return nil, err
	}
	box := &inbox{email: a.Email, svc: svc, labels: labels}

	var mails []mail
	for _, m := range list.Messages {
		full, err := svc.Users.Messages.Get("me", m.Id).Format("metadata").
			MetadataHeaders("From", "Subject", "Date").Do()
		if err != nil {
			return nil, fmt.Errorf("gmail get: %w", err)
		}
		ml := mail{Key: a.Email + "/" + m.Id, ID: m.Id, Acct: box, Snippet: html.UnescapeString(full.Snippet)}
		for _, h := range full.Payload.Headers {
			switch h.Name {
			case "From":
				ml.From = h.Value
			case "Subject":
				ml.Subject = h.Value
			case "Date":
				ml.Date = h.Value
			}
		}
		mails = append(mails, ml)
	}
	return mails, nil
}
