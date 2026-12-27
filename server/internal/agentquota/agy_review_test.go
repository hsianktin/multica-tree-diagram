package agentquota

import (
	"encoding/json"
	"testing"
	"time"
)

func TestReviewMixedFirstRead(t *testing.T) {
	for _, tc := range []struct{ name, buckets string }{
		{"normal", `[{"window":"5h","remaining_fraction":0},{"window":"weekly","remaining_fraction":1}]`},
		{"empty", `[]`},
		{"nulls", `[{"window":"5h","remaining_fraction":null},{"window":"weekly"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":1},{"window":"weekly","remaining_fraction":0.5}]},{"name":"Claude and GPT models","buckets":` + tc.buckets + `}]}}}`)
			groups, err := ParseAntigravityUsage(b)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
			var resp Response
			SetAntigravity(&resp, &AntigravityReading{ReadAt: now.Format(time.RFC3339), Groups: groups}, now, now)
			p := resp.Providers["antigravity"]
			data, _ := json.Marshal(p)
			t.Log(string(data))
			if tc.name == "normal" {
				if len(p.Groups) != 2 || p.Incomplete || p.Error != "" {
					t.Error("expected a complete reading")
				}
			} else if !p.Incomplete || p.Error == "" {
				t.Error("silent loss of the explicitly reported Claude and GPT group")
			}
		})
	}
}
