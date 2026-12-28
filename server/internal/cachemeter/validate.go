package cachemeter

import (
	"encoding/hex"
	"fmt"
	"time"
)

// Validate protects the wire/storage boundary. Absence is represented by a
// nil request or cache-write counter, never by an invented zero.
func (o Observation) Validate() error {
	if o.Version != Version || o.ObservedAt.IsZero() ||
		len(o.Provider) > 100 || len(o.Model) > 400 || len(o.SessionID) > 4096 || len(o.WorkDir) > 4096 {
		return fmt.Errorf("invalid measurement metadata")
	}
	switch o.MissingReason {
	case "", "unsupported_provider", "no_session", "transcript_unavailable", "invalid_transcript",
		"collection_timeout", "no_request_events", "invalid_task_window", "unknown_or_mixed_model",
		"no_requests_in_window", "unmeasured_boundary", "no_usage_route":
	default:
		return fmt.Errorf("unknown missing reason")
	}
	if o.MissingReason == "" && (o.First == nil || o.Last == nil) {
		return fmt.Errorf("missing request boundary")
	}
	for _, r := range []*Request{o.First, o.Last} {
		if r == nil {
			continue
		}
		if !Supported(o.Provider) || o.Model == "" || o.SessionID == "" ||
			!validRequestKey(r.Key) || r.At.IsZero() || r.At.After(o.ObservedAt) || r.Input <= 0 ||
			r.CacheRead < 0 || r.CacheRead > r.Input || r.CacheWrite != nil && *r.CacheWrite < 0 {
			return fmt.Errorf("invalid request measurement")
		}
	}
	if o.First != nil && o.Last != nil && o.First.At.After(o.Last.At) {
		return fmt.Errorf("reversed request boundaries")
	}
	if (o.PrecedingRequestAt == nil) != (o.PrecedingRequestKey == "") {
		return fmt.Errorf("missing preceding request identity")
	}
	if o.PrecedingRequestAt != nil && (!validRequestKey(o.PrecedingRequestKey) || o.PrecedingRequestAt.IsZero() ||
		o.PrecedingRequestAt.After(o.ObservedAt) || o.First != nil && o.PrecedingRequestAt.After(o.First.At)) {
		return fmt.Errorf("invalid preceding request")
	}
	return nil
}

func validRequestKey(key string) bool {
	decoded, err := hex.DecodeString(key)
	return err == nil && len(decoded) == 32
}

func (o Observation) ValidLiveWindow(start time.Time, now time.Time) bool {
	// The provider timestamps are from the daemon's clock while task start is
	// from the server. Allow small clock drift; pair eligibility uses ledger
	// bounds and does not automatically turn drift into a valid sample.
	if o.ObservedAt.After(now.Add(time.Hour)) {
		return false
	}
	for _, r := range []*Request{o.First, o.Last} {
		if r != nil && (r.At.Before(start.Add(-time.Minute)) || r.At.After(now.Add(time.Hour))) {
			return false
		}
	}
	return true
}
