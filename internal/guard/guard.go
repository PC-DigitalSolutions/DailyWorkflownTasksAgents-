// Package guard is the human-approval gate. Anything that cannot be undone
// (sending email, deleting, publishing, spending money, inviting people) is
// never executed directly by an agent. Agents call Propose, a human runs
// `agents approve <id>`, and only then can Execute run it.
package guard

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type Kind string

const (
	SendEmail   Kind = "send_email"
	Delete      Kind = "delete"
	PublishPost Kind = "publish_post"
	SpendMoney  Kind = "spend_money"
	SendInvite  Kind = "send_invite"
)

type Status string

const (
	Pending  Status = "pending"
	Approved Status = "approved"
	Rejected Status = "rejected"
	Done     Status = "done"
	Failed   Status = "failed"
)

type Action struct {
	ID       string          `json:"id"`
	Kind     Kind            `json:"kind"`
	Agent    string          `json:"agent"`
	Summary  string          `json:"summary"`
	Payload  json.RawMessage `json:"payload,omitempty"`
	Status   Status          `json:"status"`
	Created  time.Time       `json:"created"`
	Decided  *time.Time      `json:"decided,omitempty"`
	LastNote string          `json:"last_note,omitempty"`
	TaskID   string          `json:"task_id,omitempty"` // Google Tasks item you tick to approve
}

// SetTaskID links an action to the phone task that approves it.
func (q *Queue) SetTaskID(id, taskID string) {
	for i := range q.items {
		if q.items[i].ID == id {
			q.items[i].TaskID = taskID
		}
	}
}

// Executor performs an approved action. Register one per Kind as each
// integration is built; without one, approved actions simply wait.
type Executor func(a Action) error

type Queue struct {
	path      string
	items     []Action
	executors map[Kind]Executor
}

var ErrNotApproved = errors.New("action is not approved by a human")

func Open(stateDir string) (*Queue, error) {
	q := &Queue{path: filepath.Join(stateDir, "approvals.json"), executors: map[Kind]Executor{}}
	b, err := os.ReadFile(q.path)
	if errors.Is(err, os.ErrNotExist) {
		return q, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &q.items); err != nil {
		return nil, fmt.Errorf("read %s: %w", q.path, err)
	}
	return q, nil
}

func (q *Queue) Save() error {
	if err := os.MkdirAll(filepath.Dir(q.path), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(q.items, "", "  ")
	return os.WriteFile(q.path, b, 0o644)
}

// Propose adds an action waiting for a human. It never executes anything.
func (q *Queue) Propose(agent string, kind Kind, summary string, payload any) (Action, error) {
	p, err := json.Marshal(payload)
	if err != nil {
		return Action{}, err
	}
	a := Action{ID: newID(), Kind: kind, Agent: agent, Summary: summary, Payload: p, Status: Pending, Created: time.Now().UTC()}
	q.items = append(q.items, a)
	return a, nil
}

func (q *Queue) Register(k Kind, e Executor) { q.executors[k] = e }

func (q *Queue) List(statuses ...Status) []Action {
	want := map[Status]bool{}
	for _, s := range statuses {
		want[s] = true
	}
	var out []Action
	for _, a := range q.items {
		if len(want) == 0 || want[a.Status] {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

func (q *Queue) Decide(id string, approve bool) (Action, error) {
	for i := range q.items {
		if q.items[i].ID != id {
			continue
		}
		if q.items[i].Status != Pending {
			return q.items[i], fmt.Errorf("action %s is already %s", id, q.items[i].Status)
		}
		now := time.Now().UTC()
		q.items[i].Decided = &now
		q.items[i].Status = Rejected
		if approve {
			q.items[i].Status = Approved
		}
		return q.items[i], nil
	}
	return Action{}, fmt.Errorf("no action with id %s", id)
}

// Execute runs one action, but only if a human approved it.
func (q *Queue) Execute(id string) error {
	for i := range q.items {
		a := &q.items[i]
		if a.ID != id {
			continue
		}
		if a.Status != Approved {
			return ErrNotApproved
		}
		ex, ok := q.executors[a.Kind]
		if !ok {
			a.LastNote = "approved; no executor for " + string(a.Kind) + " yet"
			return nil
		}
		if err := ex(*a); err != nil {
			a.Status, a.LastNote = Failed, err.Error()
			return err
		}
		a.Status, a.LastNote = Done, ""
		return nil
	}
	return fmt.Errorf("no action with id %s", id)
}

// ExecuteApproved runs every approved action that has an executor.
func (q *Queue) ExecuteApproved() []error {
	var errs []error
	for _, a := range q.List(Approved) {
		if err := q.Execute(a.ID); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.ID, err))
		}
	}
	return errs
}

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}
