package daemon

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"time"
)

// Job-reported progress (E2).
//
// The daemon hands each job MULTICA_COMPUTE_PROGRESS, a file path. The job
// appends JSON lines {"done": n, "total": m, "unit": "...", "message": "..."}.
// On every sample the daemon reads the new complete lines, keeps a bounded
// series of (time, done) points, and derives rates, an ETA and a speed trend.
// Everything here is pure over (state, bytes, now) so the classification can be
// tested on synthetic series without a clock.

const (
	progressTrendUnknown  = "unknown"
	progressTrendSteady   = "steady"
	progressTrendSlowing  = "slowing"
	progressTrendStalled  = "stalled"
	progressTrendComplete = "complete"

	progressMaxPoints      = 512
	progressMaxRateHistory = 240
	progressMaxLineBytes   = 4096
	progressMaxMessage     = 300

	progressCadenceGaps    = 12
	progressShortIntervals = 4 // once the window fills, one normal gap accounts for at most 25% of it
	progressLongIntervals  = 8
)

type progressPolicy struct {
	// ShortWindow and LongWindow are minimum rate windows ending at the
	// evaluation time. For sparse updates they grow with the recent cadence.
	ShortWindow time.Duration
	LongWindow  time.Duration
	// EarlyWindow is the span after the first point whose rate is the
	// baseline the current rate is compared with.
	EarlyWindow time.Duration
	// SlowingDrop is the fractional drop of the short rate below the early
	// rate that counts as slowing; SlowingSustain is how long it must hold.
	SlowingDrop    float64
	SlowingSustain time.Duration
	// Stalled: no advance for max(StallFloor, StallFactor × typical interval).
	StallFloor  time.Duration
	StallFactor float64
}

func defaultProgressPolicy() progressPolicy {
	return progressPolicy{
		ShortWindow:    2 * time.Minute,
		LongWindow:     15 * time.Minute,
		EarlyWindow:    5 * time.Minute,
		SlowingDrop:    0.3,
		SlowingSustain: 2 * time.Minute,
		StallFloor:     10 * time.Minute,
		StallFactor:    5,
	}
}

type offloadProgressLine struct {
	Done    *float64 `json:"done"`
	Total   *float64 `json:"total"`
	Unit    string   `json:"unit"`
	Message string   `json:"message"`
}

type offloadProgressPoint struct {
	At   time.Time `json:"t"`
	Done float64   `json:"done"`
}

type offloadRatePoint struct {
	At   time.Time `json:"t"`
	Rate float64   `json:"rate"`
}

type offloadProgress struct {
	Done       float64    `json:"done"`
	Total      float64    `json:"total,omitempty"`
	Unit       string     `json:"unit,omitempty"`
	Message    string     `json:"message,omitempty"`
	Percent    *float64   `json:"percent,omitempty"`
	FirstAt    *time.Time `json:"first_at,omitempty"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
	AdvancedAt *time.Time `json:"advanced_at,omitempty"`

	// Rates are in units per second.
	RateShort float64 `json:"rate_short"`
	RateLong  float64 `json:"rate_long"`
	RateEarly float64 `json:"rate_early"`
	// RateSlope is the least-squares slope of the short rate over time, in
	// units/s per hour; negative means the job is getting slower.
	RateSlope              float64  `json:"rate_slope_per_hour"`
	ETASeconds             *float64 `json:"eta_seconds,omitempty"`
	TypicalIntervalSeconds float64  `json:"typical_interval_seconds,omitempty"`

	Trend        string     `json:"trend"`
	TrendSince   *time.Time `json:"trend_since,omitempty"`
	SlowingSince *time.Time `json:"slowing_candidate_since,omitempty"`
	// WindowFloor is set when the job recovers from a stall, so the rate
	// windows after recovery do not average the stall back in.
	WindowFloor *time.Time `json:"window_floor,omitempty"`

	Points       []offloadProgressPoint `json:"points,omitempty"`
	RateHistory  []offloadRatePoint     `json:"rate_history,omitempty"`
	ReadOffset   int64                  `json:"read_offset"`
	InvalidLines int                    `json:"invalid_lines,omitempty"`
}

// ingestProgress consumes the bytes appended to the progress file since the
// last read. Only complete lines are consumed; a trailing partial line is left
// for the next read. It returns how many bytes were consumed so the caller
// advances ReadOffset by exactly that amount.
func ingestProgress(p *offloadProgress, data []byte, now time.Time) int {
	consumed := 0
	for {
		idx := bytes.IndexByte(data[consumed:], '\n')
		if idx < 0 {
			// An over-long partial line is garbage; skip it rather than
			// re-reading it forever.
			if len(data)-consumed > progressMaxLineBytes {
				p.InvalidLines++
				return len(data)
			}
			return consumed
		}
		line := bytes.TrimSpace(data[consumed : consumed+idx])
		consumed += idx + 1
		if len(line) == 0 {
			continue
		}
		var in offloadProgressLine
		if len(line) > progressMaxLineBytes || json.Unmarshal(line, &in) != nil || in.Done == nil || math.IsNaN(*in.Done) || math.IsInf(*in.Done, 0) {
			p.InvalidLines++
			continue
		}
		applyProgressLine(p, in, now)
	}
}

func applyProgressLine(p *offloadProgress, in offloadProgressLine, now time.Time) {
	t := now
	p.UpdatedAt = &t
	if p.FirstAt == nil {
		first := now
		p.FirstAt = &first
	}
	if in.Total != nil && *in.Total >= 0 && !math.IsInf(*in.Total, 0) && !math.IsNaN(*in.Total) {
		p.Total = *in.Total
	}
	if in.Unit != "" {
		p.Unit = clip(in.Unit, 40)
	}
	if in.Message != "" {
		p.Message = clip(in.Message, progressMaxMessage)
	}
	done := *in.Done
	n := len(p.Points)
	if n == 0 || done != p.Points[n-1].Done {
		if n == 0 || done > p.Points[n-1].Done {
			adv := now
			p.AdvancedAt = &adv
		}
		// Several lines read in one sample share a timestamp; keep only the
		// newest so rates never divide by a zero interval.
		if n > 0 && p.Points[n-1].At.Equal(now) {
			p.Points[n-1].Done = done
		} else {
			p.Points = append(p.Points, offloadProgressPoint{At: now, Done: done})
		}
		if len(p.Points) > progressMaxPoints {
			p.Points = downsamplePoints(p.Points)
		}
	}
	p.Done = done
	if p.Total > 0 {
		pct := math.Min(100, 100*done/p.Total)
		p.Percent = &pct
	}
}

// downsamplePoints halves the interior of the series, always keeping the
// first point (the early-rate baseline) and the newest points intact.
func downsamplePoints(points []offloadProgressPoint) []offloadProgressPoint {
	keepTail := 64
	if len(points) <= keepTail+2 {
		return points
	}
	head := points[:len(points)-keepTail]
	out := make([]offloadProgressPoint, 0, len(head)/2+keepTail+1)
	for i, pt := range head {
		if i == 0 || i%2 == 0 {
			out = append(out, pt)
		}
	}
	return append(out, points[len(points)-keepTail:]...)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// rateNow is the average rate over the window ending now. The value at the
// window start is interpolated between the reported points around it (the
// series is sparse, and taking the nearest older point would stretch the
// window), and the value at now is the newest report: a job that stopped
// advancing therefore loses its rate instead of keeping its last good one.
// floor, when set, cuts the window at a stall recovery.
func rateNow(points []offloadProgressPoint, window time.Duration, now time.Time, floor *time.Time) float64 {
	n := len(points)
	if n < 2 {
		return 0
	}
	first := 0
	if floor != nil {
		for first < n-1 && points[first].At.Before(*floor) {
			first++
		}
	}
	ws := now.Add(-window)
	startAt, startDone := points[first].At, points[first].Done
	if ws.After(startAt) {
		startAt, startDone = ws, valueAt(points[first:], ws)
	}
	dt := now.Sub(startAt).Seconds()
	if dt <= 0 {
		return 0
	}
	return (points[n-1].Done - startDone) / dt
}

// valueAt linearly interpolates the reported value at t; after the newest
// point it is the newest value.
func valueAt(points []offloadProgressPoint, t time.Time) float64 {
	for i := len(points) - 1; i >= 0; i-- {
		if !points[i].At.After(t) {
			if i == len(points)-1 {
				return points[i].Done
			}
			a, b := points[i], points[i+1]
			span := b.At.Sub(a.At).Seconds()
			if span <= 0 {
				return b.Done
			}
			return a.Done + (b.Done-a.Done)*t.Sub(a.At).Seconds()/span
		}
	}
	return points[0].Done
}

func earlyRate(points []offloadProgressPoint, window time.Duration) (rate float64, endAt time.Time) {
	if len(points) < 2 {
		return 0, time.Time{}
	}
	first := points[0]
	// Include at least the first interval, even if reports are so sparse
	// that it extends past the nominal early window.
	end := 1
	for i := 2; i < len(points); i++ {
		if points[i].At.Sub(first.At) > window {
			break
		}
		end = i
	}
	dt := points[end].At.Sub(first.At).Seconds()
	if dt <= 0 {
		return 0, points[end].At
	}
	return (points[end].Done - first.Done) / dt, points[end].At
}

// adaptiveRateWindow uses the recent cadence so a bursty job is averaged
// over multiple updates, without locking in an older, slower reporting pace.
func adaptiveRateWindow(minWindow, interval time.Duration, intervals int64) time.Duration {
	if interval > time.Duration(math.MaxInt64/intervals) {
		return time.Duration(math.MaxInt64)
	}
	return max(minWindow, interval*time.Duration(intervals))
}

func typicalInterval(points []offloadProgressPoint) time.Duration {
	if len(points) < 2 {
		return 0
	}
	intervals := make([]float64, 0, len(points)-1)
	for i := 1; i < len(points); i++ {
		if points[i].Done > points[i-1].Done {
			intervals = append(intervals, points[i].At.Sub(points[i-1].At).Seconds())
		}
	}
	if len(intervals) == 0 {
		return 0
	}
	sort.Float64s(intervals)
	return time.Duration(intervals[len(intervals)/2] * float64(time.Second))
}

// rateSlopePerHour is the least-squares slope of rate against time.
func rateSlopePerHour(history []offloadRatePoint) float64 {
	n := len(history)
	if n < 3 {
		return 0
	}
	t0 := history[0].At
	var sx, sy, sxx, sxy float64
	for _, h := range history {
		x := h.At.Sub(t0).Hours()
		sx += x
		sy += h.Rate
		sxx += x * x
		sxy += x * h.Rate
	}
	den := float64(n)*sxx - sx*sx
	if den == 0 {
		return 0
	}
	return (float64(n)*sxy - sx*sy) / den
}

// evaluateProgress recomputes rates, ETA and trend as of now. It returns the
// new trend when this evaluation moved the job INTO slowing or stalled, and ""
// otherwise. The trend is shown in status and on the Compute page; no issue
// notice is posted for it (DEMO1-2566).
func evaluateProgress(p *offloadProgress, now time.Time, pol progressPolicy) string {
	if p == nil {
		return ""
	}
	prev := p.Trend
	interval := typicalInterval(p.Points)
	p.TypicalIntervalSeconds = interval.Seconds()
	stallAfter := pol.StallFloor
	if scaled := time.Duration(pol.StallFactor * float64(interval)); scaled > stallAfter {
		stallAfter = scaled
	}
	stalled := p.AdvancedAt != nil && now.Sub(*p.AdvancedAt) >= stallAfter
	complete := p.Total > 0 && p.Done >= p.Total
	if prev == progressTrendStalled && (!stalled || complete) && p.AdvancedAt != nil {
		floor := *p.AdvancedAt
		p.WindowFloor = &floor
	}

	recent := p.Points[max(0, len(p.Points)-progressCadenceGaps-1):]
	cadence := interval
	if len(recent) != len(p.Points) {
		cadence = typicalInterval(recent)
	}
	shortWindow := adaptiveRateWindow(pol.ShortWindow, cadence, progressShortIntervals)
	longWindow := adaptiveRateWindow(pol.LongWindow, cadence, progressLongIntervals)
	p.RateShort = rateNow(p.Points, shortWindow, now, p.WindowFloor)
	p.RateLong = rateNow(p.Points, longWindow, now, p.WindowFloor)
	var earlyEnd time.Time
	p.RateEarly, earlyEnd = earlyRate(p.Points, pol.EarlyWindow)
	if len(p.Points) >= 2 {
		p.RateHistory = append(p.RateHistory, offloadRatePoint{At: now, Rate: p.RateShort})
		if len(p.RateHistory) > progressMaxRateHistory {
			p.RateHistory = p.RateHistory[len(p.RateHistory)-progressMaxRateHistory:]
		}
	}
	p.RateSlope = rateSlopePerHour(p.RateHistory)
	p.ETASeconds = nil
	rate := p.RateShort
	if rate <= 0 {
		rate = p.RateLong
	}
	if !stalled && p.Total > 0 && rate > 0 && !complete {
		eta := (p.Total - p.Done) / rate
		p.ETASeconds = &eta
	}

	next := progressTrendSteady
	switch {
	case complete:
		next = progressTrendComplete
		p.SlowingSince = nil
	case stalled:
		next = progressTrendStalled
		p.SlowingSince = nil
	case len(p.Points) < 2:
		next = progressTrendUnknown
	default:
		// Compare only once the short window no longer overlaps the early
		// window, otherwise "now" is the baseline itself.
		// A job that has not advanced within the short window is heading for
		// stalled, not slowing; it gets one notice, when it stalls.
		shortStart := now.Add(-shortWindow)
		if p.WindowFloor != nil && p.WindowFloor.After(shortStart) {
			shortStart = *p.WindowFloor
		}
		comparable := p.RateEarly > 0 && !shortStart.Before(earlyEnd) &&
			p.AdvancedAt != nil && p.AdvancedAt.After(shortStart)
		if comparable && p.RateShort < (1-pol.SlowingDrop)*p.RateEarly {
			if p.SlowingSince == nil {
				since := now
				p.SlowingSince = &since
			}
			if now.Sub(*p.SlowingSince) >= pol.SlowingSustain {
				next = progressTrendSlowing
			} else if prev == progressTrendSlowing {
				next = progressTrendSlowing
			}
		} else {
			p.SlowingSince = nil
		}
	}
	if next != prev {
		since := now
		p.Trend, p.TrendSince = next, &since
		if next == progressTrendSlowing || next == progressTrendStalled {
			return next
		}
	}
	return ""
}
