package service

import (
	"testing"
	"time"
)

func TestProviderLimitRetry(t *testing.T) {
	const rate = "agent_error.provider_capacity_or_rate_limit"
	const quota = "agent_error.provider_quota_limit"
	now := time.Date(2026, 10, 29, 4, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		reason  string
		attempt int32
		message string
		want    time.Duration
	}{
		{rate, 1, "429", 0}, {rate, 2, "429", 10 * time.Second}, {rate, 3, "429", 20 * time.Second},
		{rate, 100, "429", 320 * time.Second},
		{quota, 1, "usage limit", time.Hour},
		{quota, 1, "usage limit try again in 604800 seconds", 7*24*time.Hour + time.Minute},
		{quota, 1, "usage limit try again in 5 hours", 5*time.Hour + time.Minute}, {quota, 2, "usage limit", 2 * time.Hour},
		{quota, 1, "usage limit resets at 2026-10-29T09:00:00Z", 5*time.Hour + time.Minute},
		{quota, 1, "usage limit resets at 2020-10-29T09:00:00Z", time.Hour},
		{"timeout", 1, "resets at 2026-10-29T09:00:00Z", 0},
	} {
		if got := retryDelayWithReset(tc.reason, tc.attempt, tc.message, now); got != tc.want {
			t.Errorf("delay(%s,%d,%q)=%s want %s", tc.reason, tc.attempt, tc.message, got, tc.want)
		}
	}
	for _, reason := range []string{rate, quota} {
		if retryAttemptCeiling(reason, 1) != 1 {
			t.Fatal("disabled retry revived")
		}
		if retryAttemptCeiling(reason, 2) != 5 {
			t.Fatal("missing bounded limit budget")
		}
	}
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"usage limit", true}, {"You've hit your limit", true}, {"insufficient_balance", false}, {"Payment Required", false}, {"credits exhausted", false}, {"quota exhausted", false},
	} {
		if got := providerLimitRetryAllowed(quota, tc.message); got != tc.want {
			t.Errorf("allowed(%q)=%v", tc.message, got)
		}
	}
}

func TestNativeProviderResetFormats(t *testing.T) {
	now := time.Date(2026, 10, 29, 4, 0, 0, 0, time.UTC)
	cases := []struct {
		message string
		want    time.Time
	}{
		{`{"type":"usage_limit_reached","resets_at":1793264400}`, time.Unix(1793264400, 0)},
		{"You've hit your limit · resets 11pm (America/Los_Angeles)", time.Date(2026, 10, 29, 6, 0, 0, 0, time.UTC)},
		{"You've hit your limit · resets 2:30am (UTC)", time.Date(2026, 10, 30, 2, 30, 0, 0, time.UTC)},
		{"resets 2:30am (Invalid/Zone)", time.Time{}},
	}
	for _, tc := range cases {
		if got := resetTimeAt(tc.message, now); !got.Equal(tc.want) {
			t.Errorf("reset(%q)=%s want %s", tc.message, got, tc.want)
		}
	}
	for _, message := range []string{"usage_limit_reached", "usageLimitExceeded", "You've hit your limit"} {
		if !providerLimitRetryAllowed("agent_error.provider_quota_limit", message) {
			t.Errorf("usage failure not retryable: %s", message)
		}
	}
}
