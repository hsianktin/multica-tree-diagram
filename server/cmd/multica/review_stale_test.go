package main

import (
	"strings"
	"testing"
)

func TestReviewStaleZero(t *testing.T) {
	zero := 0.0
	for _, status := range []string{"available", "stale"} {
		got := formatDispatchAllowance([]dispatchCLISource{{Source: "magpie", Account: "claude", Status: status, Tightest: &dispatchCLIWindow{Name: "5 hours", Remaining: &zero}}})
		t.Log(status, got)
		if strings.Contains(got, "(exhausted)") != (status == "available") {
			t.Errorf("only a current zero can establish exhaustion: %s", got)
		}
	}
}

// A stale reading names when it was read and says the current allowance is
// unknown; a carried group is also marked incomplete. Fresh 0, 62 and a
// missing reading are covered by TestFormatDispatchAllowanceKeepsUnknownApartFromExhausted.
func TestFormatDispatchAllowanceStaleNamesReadTime(t *testing.T) {
	zero, at := 0.0, "2026-12-15T00:00:00Z"
	got := formatDispatchAllowance([]dispatchCLISource{{Source: "antigravity", Group: "Claude/GPT", Status: "stale", ReadAt: &at, Incomplete: true, Tightest: &dispatchCLIWindow{Name: "5 hours", Remaining: &zero}}})
	want := "antigravity Claude/GPT 0% 5 hours reset unknown (stale, read 2026-12-15T00:00:00Z; current allowance unknown) (incomplete)"
	if got != want {
		t.Errorf("format = %q, want %q", got, want)
	}
}
