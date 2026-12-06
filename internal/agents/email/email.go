// Package email is Agent 1: inbox triage. It scores new mail for urgency,
// labels it in Gmail, and turns anything that needs a human into a Google Task.
// It never sends, archives or deletes mail. Sending replies will come later,
// and only through the guard approval queue.
package email

import (
	"context"
	"fmt"
	"html"
	"sort"
	"strings"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
	"dailyagents/internal/gws"
)

const (
	labelTriaged = "AI-Triaged"
	labelUrgent  = "AI-Urgent" // urgency 4-5
	labelLater   = "AI-Later"  // urgency 1-2
)

type triage struct {
	ID         string `json:"id"`
	Urgency    int    `json:"urgency"`  // 1 (ignore) .. 5 (today, critical)
	Category   string `json:"category"` // client, school, job, billing, personal, promo, newsletter, other
	Summary    string `json:"summary"`
	NeedsReply bool   `json:"needs_reply"`
	Tasks      []struct {
		Title string `json:"title"`
		Due   string `json:"due"` // YYYY-MM-DD or ""
	} `json:"human_tasks"`
}

type mail struct {
	ID, From, Subject, Date, Snippet string
}

func Run(ctx context.Context, d agents.Deps) error {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(d.Google))
	if err != nil {
		return err
	}
	q := "in:inbox is:unread newer_than:3d -label:" + labelTriaged
	list, err := svc.Users.Messages.List("me").Q(q).MaxResults(int64(d.Cfg.MaxEmailsPerRun)).Do()
	if err != nil {
		return fmt.Errorf("gmail list: %w", err)
	}
	if len(list.Messages) == 0 {
		fmt.Println("email: no new mail")
		return nil // no Claude call, no cost
	}

	var mails []mail
	for _, m := range list.Messages {
		full, err := svc.Users.Messages.Get("me", m.Id).Format("metadata").
			MetadataHeaders("From", "Subject", "Date").Do()
		if err != nil {
			return fmt.Errorf("gmail get: %w", err)
		}
		ml := mail{ID: m.Id, Snippet: html.UnescapeString(full.Snippet)}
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

	// One batched call for all messages keeps cost low.
	var sb strings.Builder
	for _, m := range mails {
		fmt.Fprintf(&sb, "<email id=%q>\nFrom: %s\nSubject: %s\nDate: %s\nPreview: %s\n</email>\n",
			m.ID, m.From, m.Subject, m.Date, m.Snippet)
	}
	system := `You triage email for a busy recent graduate who is starting a business.
Urgency: 5 = must act today (client, money, deadline, boss, school), 4 = this week,
3 = normal, 2 = low, 1 = promo/newsletter/noise.
human_tasks: only concrete actions the person must do themselves, phrased as a
short imperative ("Send invoice to Acme"), with a due date if the email gives one.
Return {"results":[{"id","urgency","category","summary","needs_reply","human_tasks":[{"title","due"}]}]}
with one result per email id.
` + agents.UntrustedNote
	var out struct {
		Results []triage `json:"results"`
	}
	if err := d.LLM.JSON(ctx, d.Cfg.TriageModel, system, sb.String(), 2500, &out); err != nil {
		return err
	}

	byID := map[string]mail{}
	for _, m := range mails {
		byID[m.ID] = m
	}
	labels, err := ensureLabels(svc, d.Cfg.DryRun, labelTriaged, labelUrgent, labelLater)
	if err != nil {
		return err
	}

	sort.Slice(out.Results, func(i, j int) bool { return out.Results[i].Urgency > out.Results[j].Urgency })
	for _, r := range out.Results {
		m, ok := byID[r.ID]
		if !ok {
			continue // ignore ids the model invented
		}
		fmt.Printf("email: [%d] %-10s %s — %s\n", r.Urgency, r.Category, m.Subject, r.Summary)

		add := []string{labels[labelTriaged]}
		if r.Urgency >= 4 {
			add = append(add, labels[labelUrgent])
		} else if r.Urgency <= 2 {
			add = append(add, labels[labelLater])
		}
		if !d.Cfg.DryRun {
			// Labels only: reversible, does not mark read, archive or delete.
			if _, err := svc.Users.Messages.Modify("me", r.ID, &gmail.ModifyMessageRequest{AddLabelIds: add}).Do(); err != nil {
				return fmt.Errorf("gmail label: %w", err)
			}
		}

		link := "https://mail.google.com/mail/u/0/#all/" + r.ID
		for _, t := range r.Tasks {
			if _, err := d.Tasks.Add(t.Title, r.Summary+"\n"+link, gws.ParseDate(t.Due)); err != nil {
				return err
			}
		}
		if r.NeedsReply && r.Urgency >= 4 {
			if _, err := d.Tasks.Add("Reply: "+m.Subject, "From "+m.From+"\n"+r.Summary+"\n"+link, d.Today()); err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureLabels(svc *gmail.Service, dryRun bool, names ...string) (map[string]string, error) {
	res, err := svc.Users.Labels.List("me").Do()
	if err != nil {
		return nil, fmt.Errorf("gmail labels: %w", err)
	}
	ids := map[string]string{}
	for _, l := range res.Labels {
		ids[l.Name] = l.Id
	}
	for _, n := range names {
		if _, ok := ids[n]; ok || dryRun {
			continue
		}
		l, err := svc.Users.Labels.Create("me", &gmail.Label{Name: n,
			LabelListVisibility: "labelShow", MessageListVisibility: "show"}).Do()
		if err != nil {
			return nil, fmt.Errorf("create label %s: %w", n, err)
		}
		ids[n] = l.Id
	}
	return ids, nil
}
