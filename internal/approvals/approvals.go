// Package approvals lets you approve agent actions from your phone.
// Every action waiting in the guard queue becomes a task due today in the
// "AI Approvals" list in Google Tasks (Gmail, Calendar and the Tasks app all
// show it). Tick the task to approve. Delete the task to reject.
// The next run picks up your choice.
package approvals

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dailyagents/internal/guard"
	"dailyagents/internal/gws"
)

type Result struct {
	Posted, Approved, Rejected int
}

func Sync(q *guard.Queue, list *gws.TaskWriter, dryRun bool) (Result, error) {
	var res Result
	for _, a := range q.List(guard.Pending) {
		// New action: post it to your phone as a task.
		if a.TaskID == "" {
			if dryRun {
				fmt.Printf("  [dry-run] approval task: %s\n", title(a))
				continue
			}
			id, err := list.Insert(title(a), notes(a), time.Now())
			if err != nil {
				return res, fmt.Errorf("post approval %s: %w", a.ID, err)
			}
			q.SetTaskID(a.ID, id)
			res.Posted++
			continue
		}
		// Already posted: did you tick it or delete it?
		done, gone, err := list.Status(a.TaskID)
		if err != nil {
			return res, fmt.Errorf("check approval %s: %w", a.ID, err)
		}
		switch {
		case done:
			q.Decide(a.ID, true)
			res.Approved++
		case gone:
			q.Decide(a.ID, false)
			res.Rejected++
		}
	}
	return res, nil
}

var verbs = map[guard.Kind]string{
	guard.SendEmail:   "Send email",
	guard.Delete:      "Delete",
	guard.PublishPost: "Publish post",
	guard.SpendMoney:  "Spend money",
	guard.SendInvite:  "Send invite",
}

func title(a guard.Action) string {
	v := verbs[a.Kind]
	if v == "" {
		v = string(a.Kind)
	}
	return "APPROVE? " + v + ": " + a.Summary
}

func notes(a guard.Action) string {
	var sb strings.Builder
	sb.WriteString("Tick this task to approve. Delete it to reject.\n")
	fmt.Fprintf(&sb, "From the %s agent, id %s.\n\n", a.Agent, a.ID)
	var pretty map[string]any
	if json.Unmarshal(a.Payload, &pretty) == nil {
		for k, v := range pretty {
			fmt.Fprintf(&sb, "%s: %v\n", k, v)
		}
	}
	s := sb.String()
	if len(s) > 7000 { // Google Tasks notes max is 8192
		s = s[:7000] + "..."
	}
	return s
}
