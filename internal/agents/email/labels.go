package email

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
)

// Labels the agent uses. AI-Triaged is a hidden marker ("already done");
// the rest are colored so they stand out in Gmail on PC and phone.
const (
	labelTriaged = "AI-Triaged"
	labelUrgent  = "AI-Urgent" // urgency 4-5
	labelLater   = "AI-Later"  // urgency 1-2
)

// Categories the AI must choose from. Each becomes a Gmail label "AI-<name>".
var categories = []string{"Finance", "Work", "Business", "School", "Security", "Personal", "Shopping", "Promotions", "Newsletters", "Social", "Other"}

type color struct{ bg, text string }

// Colors from Gmail's allowed label palette.
var labelColors = map[string]color{
	labelUrgent:      {"#cc3a21", "#ffffff"}, // red
	labelLater:       {"#cccccc", "#000000"}, // gray
	"AI-Finance":     {"#16a766", "#ffffff"}, // green
	"AI-Work":        {"#4a86e8", "#ffffff"}, // blue
	"AI-Business":    {"#285bac", "#ffffff"}, // dark blue
	"AI-School":      {"#a479e2", "#ffffff"}, // purple
	"AI-Security":    {"#ffad47", "#000000"}, // orange
	"AI-Personal":    {"#f691b3", "#000000"}, // pink
	"AI-Shopping":    {"#fad165", "#000000"}, // yellow
	"AI-Promotions":  {"#efefef", "#000000"},
	"AI-Newsletters": {"#efefef", "#000000"},
	"AI-Social":      {"#43d692", "#000000"},
	"AI-Other":       {"#efefef", "#000000"},
}

// categoryLabel maps whatever the AI said to one of our fixed labels.
func categoryLabel(c string) string {
	c = strings.TrimSpace(strings.ToLower(c))
	for _, k := range categories {
		if strings.ToLower(k) == c {
			return "AI-" + k
		}
	}
	return "AI-Other"
}

func allLabelNames() []string {
	names := []string{labelTriaged, labelUrgent, labelLater}
	for _, c := range categories {
		names = append(names, "AI-"+c)
	}
	return names
}

// ensureLabels makes sure every label exists (with its color) and returns name -> id.
func ensureLabels(svc *gmail.Service, dryRun bool, names ...string) (map[string]string, error) {
	res, err := svc.Users.Labels.List("me").Do()
	if err != nil {
		return nil, fmt.Errorf("gmail labels: %w", err)
	}
	ids := map[string]string{}
	have := map[string]*gmail.Label{}
	for _, l := range res.Labels {
		ids[l.Name] = l.Id
		have[l.Name] = l
	}
	if dryRun {
		return ids, nil
	}
	for _, n := range names {
		want := &gmail.Label{Name: n, LabelListVisibility: "labelShow", MessageListVisibility: "show"}
		if n == labelTriaged || n == labelWasUnread {
			want.LabelListVisibility, want.MessageListVisibility = "labelHide", "hide" // a marker, not for reading
		}
		if c, ok := labelColors[n]; ok {
			want.Color = &gmail.LabelColor{BackgroundColor: c.bg, TextColor: c.text}
		}

		if l, ok := have[n]; ok {
			// Existing label: update color/visibility if needed. Best effort.
			if want.Color != nil && (l.Color == nil || l.Color.BackgroundColor != want.Color.BackgroundColor) || l.MessageListVisibility != want.MessageListVisibility {
				svc.Users.Labels.Patch("me", l.Id, want).Do()
			}
			continue
		}
		l, err := svc.Users.Labels.Create("me", want).Do()
		if err != nil && want.Color != nil {
			want.Color = nil // color not allowed? create it plain
			l, err = svc.Users.Labels.Create("me", want).Do()
		}
		if err != nil {
			return nil, fmt.Errorf("create label %s: %w", n, err)
		}
		ids[n] = l.Id
	}
	return ids, nil
}

// Reset removes this agent's labels from mail it triaged in the last few
// days, so the next run triages it again (with categories, stars and read).
// Only labels are removed; no email is changed otherwise.
func Reset(svc *gmail.Service, days int) (int, error) {
	ids, err := ensureLabels(svc, true)
	if err != nil {
		return 0, err
	}
	var remove []string
	for _, n := range allLabelNames() {
		if id := ids[n]; id != "" {
			remove = append(remove, id)
		}
	}
	if ids[labelTriaged] == "" {
		return 0, nil
	}
	q := fmt.Sprintf("label:%s newer_than:%dd", labelTriaged, days)
	var msgIDs []string
	err = svc.Users.Messages.List("me").Q(q).MaxResults(500).Pages(context.Background(), func(page *gmail.ListMessagesResponse) error {
		for _, m := range page.Messages {
			msgIDs = append(msgIDs, m.Id)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	// Collect first, change after: changing while paging would skip messages.
	for start := 0; start < len(msgIDs); start += 1000 {
		chunk := msgIDs[start:min(start+1000, len(msgIDs))]
		if err := svc.Users.Messages.BatchModify("me", &gmail.BatchModifyMessagesRequest{Ids: chunk, RemoveLabelIds: remove}).Do(); err != nil {
			return start, err
		}
	}
	return len(msgIDs), nil
}

// ResetAccount runs Reset on one connected account.
func ResetAccount(ctx context.Context, a agents.Account, days int) (int, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return 0, err
	}
	return Reset(svc, days)
}

// labelWasUnread marks mail that MarkOldRead marked as read, so it can be undone.
const labelWasUnread = "AI-Was-Unread"

// MarkOldRead marks every unread inbox email older than `days` as read,
// without AI. Each one gets the hidden AI-Was-Unread label, so UndoMarkOldRead
// can put it back exactly as it was. Returns how many emails changed.
func MarkOldRead(ctx context.Context, a agents.Account, days int, undo bool) (int, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return 0, err
	}
	ids, err := ensureLabels(svc, false, labelWasUnread)
	if err != nil {
		return 0, err
	}
	marker := ids[labelWasUnread]
	q := fmt.Sprintf("in:inbox is:unread older_than:%dd", days)
	if undo {
		q = "label:" + labelWasUnread
	}
	var msgIDs []string
	err = svc.Users.Messages.List("me").Q(q).MaxResults(500).Pages(ctx, func(p *gmail.ListMessagesResponse) error {
		for _, m := range p.Messages {
			msgIDs = append(msgIDs, m.Id)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	req := &gmail.BatchModifyMessagesRequest{AddLabelIds: []string{marker}, RemoveLabelIds: []string{"UNREAD"}}
	if undo {
		req = &gmail.BatchModifyMessagesRequest{AddLabelIds: []string{"UNREAD"}, RemoveLabelIds: []string{marker}}
	}
	for start := 0; start < len(msgIDs); start += 1000 { // Gmail allows 1000 per batch
		req.Ids = msgIDs[start:min(start+1000, len(msgIDs))]
		if err := svc.Users.Messages.BatchModify("me", req).Do(); err != nil {
			return start, err
		}
	}
	return len(msgIDs), nil
}
