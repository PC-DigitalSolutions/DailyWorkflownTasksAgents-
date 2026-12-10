package email

import (
	"slices"
	"testing"
)

func TestCategoryLabel(t *testing.T) {
	cases := map[string]string{"Finance": "AI-Finance", " security ": "AI-Security", "Bills & Finance": "AI-Other", "": "AI-Other"}
	for in, want := range cases {
		if got := categoryLabel(in); got != want {
			t.Errorf("categoryLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChangesMarksReadAndStarsUrgent(t *testing.T) {
	ids := map[string]string{labelTriaged: "T", labelUrgent: "U", labelLater: "L", "AI-Finance": "F"}

	req := changes(ids, triage{Urgency: 5, Category: "finance"}, true)
	for _, want := range []string{"T", "F", "U", "STARRED"} {
		if !slices.Contains(req.AddLabelIds, want) {
			t.Errorf("urgent mail missing %s: %v", want, req.AddLabelIds)
		}
	}
	if !slices.Contains(req.RemoveLabelIds, "UNREAD") {
		t.Error("mail was not marked read")
	}

	req = changes(ids, triage{Urgency: 1, Category: "promotions"}, false)
	if slices.Contains(req.AddLabelIds, "STARRED") || len(req.RemoveLabelIds) != 0 {
		t.Errorf("low mail starred or marked read with markRead=false: %+v", req)
	}
	if !slices.Contains(req.AddLabelIds, "L") {
		t.Error("low mail missing AI-Later")
	}
}
