package service

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func isProviderLimit(reason string) bool {
	return reason == string(taskfailure.ReasonAgentProviderCapacityOrRateLimit) || reason == string(taskfailure.ReasonAgentProviderQuotaLimit)
}

// Billing failures require intervention; renewable usage limits can be deferred.
func providerLimitRetryAllowed(reason, message string) bool {
	if reason != string(taskfailure.ReasonAgentProviderQuotaLimit) {
		return true
	}
	lower := strings.ToLower(message)
	for _, billing := range []string{"insufficient_balance", "payment required", "balance is too low", "credits"} {
		if strings.Contains(lower, billing) {
			return false
		}
	}
	return strings.Contains(lower, "usage limit") || strings.Contains(lower, "usage_limit") || strings.Contains(lower, "usagelimitexceeded") || strings.Contains(lower, "hit your limit") || !resetTime(message).IsZero()
}

var resetTimestampPattern = regexp.MustCompile(`(?i)(?:resets?\s*(?:at|on)?|resets_at|resetsAt|retry_at)["\s:=]+(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))`)

var relativeResetPattern = regexp.MustCompile(`(?i)(?:try again in|resets? in|retry[-_ ]after)["\s:=]+(\d+)\s*(seconds?|secs?|minutes?|mins?|hours?|s\b|m\b|h\b)`)

var resetUnixPattern = regexp.MustCompile(`(?i)(?:resets_at|resetsAt|retry_at)["\s:=]+(\d{10})\b`)
var resetClockPattern = regexp.MustCompile(`(?i)resets?\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)\s*\(([A-Za-z_]+(?:/[A-Za-z_+-]+)+|UTC|GMT)\)`)

func resetTime(message string) time.Time { return resetTimeAt(message, time.Now()) }

func resetTimeAt(message string, now time.Time) time.Time {
	var latest time.Time
	for _, match := range resetTimestampPattern.FindAllStringSubmatch(message, -1) {
		if parsed, err := time.Parse(time.RFC3339Nano, match[1]); err == nil && parsed.After(latest) {
			latest = parsed
		}
	}
	for _, match := range resetUnixPattern.FindAllStringSubmatch(message, -1) {
		seconds, err := strconv.ParseInt(match[1], 10, 64)
		if err == nil {
			if parsed := time.Unix(seconds, 0); parsed.After(latest) {
				latest = parsed
			}
		}
	}
	for _, match := range resetClockPattern.FindAllStringSubmatch(message, -1) {
		zone, err := time.LoadLocation(match[4])
		if err != nil {
			continue
		}
		hour, _ := strconv.Atoi(match[1])
		minute := 0
		if match[2] != "" {
			minute, _ = strconv.Atoi(match[2])
		}
		if hour < 1 || hour > 12 || minute > 59 {
			continue
		}
		hour %= 12
		if strings.EqualFold(match[3], "pm") {
			hour += 12
		}
		local := now.In(zone)
		parsed := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, zone)
		if !parsed.After(now) {
			parsed = parsed.AddDate(0, 0, 1)
		}
		if parsed.After(latest) {
			latest = parsed
		}
	}
	return latest
}

func retryDelayWithReset(reason string, attempt int32, message string, now time.Time) time.Duration {
	delay := retryDelayForAttempt(reason, attempt)
	if !isProviderLimit(reason) {
		return delay
	}
	for _, match := range relativeResetPattern.FindAllStringSubmatch(message, -1) {
		value, err := strconv.ParseInt(match[1], 10, 32)
		if err != nil {
			continue
		}
		unit := time.Second
		switch strings.ToLower(match[2][:1]) {
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		}
		if value > int64((time.Duration(1<<63-1)-time.Minute)/unit) {
			continue
		}
		if wait := time.Duration(value)*unit + time.Minute; wait > delay {
			delay = wait
		}
	}
	if reset := resetTimeAt(message, now); reset.After(now) {
		// Avoid racing the provider's quota window boundary.
		if wait := reset.Sub(now) + time.Minute; wait > delay {
			delay = wait
		}
	}
	return delay
}
