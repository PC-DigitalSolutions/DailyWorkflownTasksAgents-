package guard

import (
	"errors"
	"testing"
)

func TestPendingActionsNeverExecute(t *testing.T) {
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	q.Register(SendEmail, func(Action) error { ran = true; return nil })

	a, _ := q.Propose("email", SendEmail, "reply to Bob", map[string]string{"to": "bob@example.com"})
	if err := q.Execute(a.ID); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("want ErrNotApproved, got %v", err)
	}
	if errs := q.ExecuteApproved(); len(errs) != 0 || ran {
		t.Fatal("pending action ran without approval")
	}

	if _, err := q.Decide(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := q.Execute(a.ID); !errors.Is(err, ErrNotApproved) || ran {
		t.Fatal("rejected action ran")
	}
}

func TestApprovedActionExecutesOnce(t *testing.T) {
	dir := t.TempDir()
	q, _ := Open(dir)
	count := 0
	q.Register(PublishPost, func(Action) error { count++; return nil })
	a, _ := q.Propose("social", PublishPost, "post", nil)
	q.Decide(a.ID, true)
	q.ExecuteApproved()
	q.ExecuteApproved()
	if count != 1 {
		t.Fatalf("want 1 run, got %d", count)
	}
	if err := q.Save(); err != nil {
		t.Fatal(err)
	}
	q2, _ := Open(dir)
	if got := q2.List(Done); len(got) != 1 {
		t.Fatalf("state not saved, got %v", got)
	}
}
