package taskfailure

import "testing"

func TestNormalizeLegacyProviderLimit(t *testing.T) {
	for _, tc := range []struct {
		reason, message string
		want            Reason
	}{
		{"agent_error.unknown", "rate_limit", ReasonAgentProviderCapacityOrRateLimit},
		{"agent_error", "usage_limit_reached", ReasonAgentProviderQuotaLimit},
		{"agent_error.unknown", "usageLimitExceeded: try later", ReasonAgentProviderQuotaLimit},
		{string(ReasonAgentContextOverflow), "rate_limit", ReasonAgentContextOverflow},
		{"agent_error.unknown", "something else", ReasonAgentUnknown},
	} {
		if got := NormalizeDaemonReason(tc.reason, tc.message); got != tc.want {
			t.Errorf("normalize(%q,%q)=%s want %s", tc.reason, tc.message, got, tc.want)
		}
	}
}
