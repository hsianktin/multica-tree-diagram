package util

import (
	"testing"
	"time"
)

func TestParseInputSchedules(t *testing.T) {
	now := time.Date(2026, 10, 29, 4, 0, 0, 0, time.UTC)
	mention := "[@Agent](mention://agent/11111111-1111-1111-1111-111111111111)"
	for _, tc := range []struct {
		suffix string
		wait   time.Duration
		bad    bool
	}{
		{"#+5h", 5 * time.Hour, false}, {"#+30m", 30 * time.Minute, false}, {"#+2d", 48 * time.Hour, false},
		{"#2026-10-29T09:00:00Z", 5 * time.Hour, false}, {"#@2026-10-29T02:00:00-07:00", 5 * time.Hour, false},
		{"#+", 0, true}, {"#+nonsense", 0, true}, {"#+0h", 0, true}, {"#+-1h", 0, true}, {"#+99999999d", 0, true},
		{"#2026-", 0, true}, {"#2026-10-29T09:00:00", 0, true},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			parsed, err := ParseInputSchedules(mention+" "+tc.suffix+" do this later", now)
			if tc.bad {
				if err == nil {
					t.Fatal("malformed schedule accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(parsed) != 1 || parsed["11111111-1111-1111-1111-111111111111"].RunAt.Sub(now) != tc.wait {
				t.Fatalf("parsed=%+v", parsed)
			}
		})
	}
	for _, content := range []string{"`" + mention + " #+5h`", "> " + mention + " #+5h", "```\n" + mention + " #+5h\n```"} {
		parsed, err := ParseInputSchedules(content, now)
		if err != nil || len(parsed) != 0 {
			t.Fatalf("example scheduled: %s", content)
		}
	}
	parsed, err := ParseInputSchedules(mention+" #+5h\n"+mention+" #+6h", now)
	if err == nil {
		t.Fatalf("conflicting schedules accepted: %+v", parsed)
	}
}

func TestInputScheduleRequiresAgentAndAcceptsLineBreak(t *testing.T) {
	mention := "[@Agent](mention://agent/11111111-1111-1111-1111-111111111111)"
	now := time.Now()
	parsed, err := ParseInputSchedules(mention+"\n#+5h task", now)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("line-break schedule rejected: %+v %v", parsed, err)
	}
	for _, body := range []string{"#+5h task", "#+5h " + mention, mention + " do it #+5h"} {
		if _, err := ParseInputSchedules(body, now); err == nil {
			t.Errorf("ambiguous directive can trigger immediately: %s", body)
		}
	}
}
