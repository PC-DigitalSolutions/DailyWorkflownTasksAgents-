package config

import "testing"

func TestParseAccounts(t *testing.T) {
	got := parseAccounts("A@Gmail.com=1//tok-a\n b@gmail.com=1//tok=b  junk", "")
	if len(got) != 2 {
		t.Fatalf("want 2 accounts, got %v", got)
	}
	if got[0].Email != "a@gmail.com" || got[1].RefreshToken != "1//tok=b" {
		t.Fatalf("bad parse: %+v", got)
	}
	if legacy := parseAccounts("", "1//old"); len(legacy) != 1 || legacy[0].RefreshToken != "1//old" {
		t.Fatalf("legacy token not used: %+v", legacy)
	}
}
