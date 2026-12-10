// Package calendar is Agent 2: appointments, follow-ups and deadlines.
// It reads the calendar (read-only), prints a short agenda, and creates prep
// and follow-up tasks. Creating or changing events that invite other people
// is a guarded action and will go through the approval queue.
package calendar

import (
	"context"
	"fmt"
	"strings"
	"time"

	gcal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
	"dailyagents/internal/gws"
)

type plan struct {
	Agenda string `json:"agenda"` // 3-6 lines for today and tomorrow
	Tasks  []struct {
		Key   string `json:"key"`   // event id + kind, used to avoid repeats
		Kind  string `json:"kind"`  // prep, follow_up, deadline
		Title string `json:"title"` // imperative
		Due   string `json:"due"`   // YYYY-MM-DD
	} `json:"tasks"`
}

func Run(ctx context.Context, d agents.Deps) error {
	now := time.Now().In(d.Loc)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Now: %s\n", now.Format("Mon 2006-01-02 15:04 MST"))
	count := 0
	for _, a := range d.Accounts {
		evs, err := events(ctx, a, now)
		if err != nil {
			fmt.Printf("calendar: %s skipped: %v\n", a.Email, err)
			continue
		}
		for _, e := range evs {
			start := e.Start.DateTime
			// Show times in your own time zone, not UTC.
			if t, err := time.Parse(time.RFC3339, start); err == nil {
				start = t.In(d.Loc).Format("Mon Jan 2 3:04 PM")
			}
			if start == "" {
				start = e.Start.Date + " (all day)"
			}
			// The id carries the account so the same meeting in two calendars stays distinct.
			fmt.Fprintf(&sb, "<event id=%q calendar=%q>\nTitle: %s\nStart: %s\nAttendees: %d\nNotes: %s\n</event>\n",
				a.Email+"/"+e.Id, a.Email, e.Summary, start, len(e.Attendees), clip(e.Description, 300))
			count++
		}
	}
	if count == 0 {
		fmt.Println("calendar: nothing in the next 7 days")
		return nil
	}
	system := `You plan the week for a busy recent graduate starting a business.
From the events, produce:
- agenda: a 3-6 line plain-text summary of today and tomorrow.
- tasks: prep tasks for important upcoming meetings (due the day before),
  follow-up tasks for meetings in the last 48 hours that had other attendees
  (due today), and deadline reminders for events that look like due dates.
  Skip routine events. key = "<event id>:<kind>".
Return {"agenda": "...", "tasks":[{"key","kind","title","due"}]}.
` + agents.UntrustedNote
	var p plan
	if err := d.LLM.JSON(ctx, d.Cfg.TriageModel, system, sb.String(), 1500, &p); err != nil {
		return err
	}

	if d.Cfg.Verbose {
		fmt.Println("calendar agenda:\n" + p.Agenda)
	}
	fmt.Printf("calendar: %d events read, %d tasks suggested\n", count, len(p.Tasks))
	for _, t := range p.Tasks {
		if t.Key != "" && d.State.Seen("cal:"+t.Key) {
			continue
		}
		if _, err := d.Tasks.Add(t.Title, "From calendar agent ("+t.Kind+")", gws.ParseDate(t.Due)); err != nil {
			return err
		}
		if t.Key != "" && !d.Cfg.DryRun {
			d.State.MarkSeen("cal:" + t.Key)
		}
	}
	return nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// events lists one account's primary calendar from 2 days ago to 7 days ahead.
func events(ctx context.Context, a agents.Account, now time.Time) ([]*gcal.Event, error) {
	svc, err := gcal.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return nil, err
	}
	res, err := svc.Events.List("primary").
		TimeMin(now.Add(-48 * time.Hour).Format(time.RFC3339)). // recent past, for follow-ups
		TimeMax(now.Add(7 * 24 * time.Hour).Format(time.RFC3339)).
		SingleEvents(true).OrderBy("startTime").MaxResults(60).Do()
	if err != nil {
		return nil, fmt.Errorf("calendar list: %w", err)
	}
	return res.Items, nil
}
