package gws

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/tasks/v1"
)

// TaskWriter adds human to-dos to one Google Tasks list, skipping duplicates.
// Creating a task is reversible, so it is allowed without approval.
type TaskWriter struct {
	svc      *tasks.Service
	listID   string
	existing map[string]bool
	DryRun   bool
}

func NewTaskWriter(ctx context.Context, hc *http.Client, listName string, dryRun bool) (*TaskWriter, error) {
	svc, err := tasks.NewService(ctx, option.WithHTTPClient(hc))
	if err != nil {
		return nil, err
	}
	tw := &TaskWriter{svc: svc, existing: map[string]bool{}, DryRun: dryRun}

	lists, err := svc.Tasklists.List().MaxResults(100).Do()
	if err != nil {
		return nil, fmt.Errorf("list task lists: %w", err)
	}
	for _, l := range lists.Items {
		if l.Title == listName {
			tw.listID = l.Id
		}
	}
	if tw.listID == "" {
		if dryRun {
			return tw, nil
		}
		l, err := svc.Tasklists.Insert(&tasks.TaskList{Title: listName}).Do()
		if err != nil {
			return nil, fmt.Errorf("create task list: %w", err)
		}
		tw.listID = l.Id
	}
	open, err := svc.Tasks.List(tw.listID).ShowCompleted(false).MaxResults(100).Do()
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	for _, t := range open.Items {
		tw.existing[norm(t.Title)] = true
	}
	return tw, nil
}

// Add creates a task. due may be zero. Returns false if it was a duplicate.
func (tw *TaskWriter) Add(title, notes string, due time.Time) (bool, error) {
	if tw.existing[norm(title)] {
		return false, nil
	}
	tw.existing[norm(title)] = true
	if tw.DryRun {
		fmt.Printf("  [dry-run] task: %s\n", title)
		return true, nil
	}
	t := &tasks.Task{Title: title, Notes: notes}
	if !due.IsZero() {
		d := time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.UTC)
		t.Due = d.Format(time.RFC3339)
	}
	_, err := tw.svc.Tasks.Insert(tw.listID, t).Do()
	return err == nil, err
}

func norm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ParseDate accepts YYYY-MM-DD or RFC3339; returns zero time if empty/invalid.
func ParseDate(s string) time.Time {
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
}
