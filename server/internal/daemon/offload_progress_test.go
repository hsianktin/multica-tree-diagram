package daemon

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// Canonical tests for job-reported progress parsing, rates, ETA and the
// steady/slowing/stalled classification (E2). They drive the pure functions
// over synthetic series with explicit times.

var t0 = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

func line(done, total float64) string {
	return fmt.Sprintf(`{"done": %g, "total": %g, "unit": "steps", "message": "step %g"}`+"\n", done, total, done)
}

func TestIngestProgressParsesCompleteLinesOnly(t *testing.T) {
	p := &offloadProgress{}
	data := []byte(line(1, 10) + "not json\n" + `{"total": 5}` + "\n" + `{"done": 2, "to`)
	n := ingestProgress(p, data, t0)
	if p.Done != 1 || p.Total != 10 || p.Unit != "steps" || p.Message != "step 1" {
		t.Fatalf("progress = %+v", p)
	}
	if p.InvalidLines != 2 {
		t.Fatalf("invalid lines = %d, want 2 (bad JSON, missing done)", p.InvalidLines)
	}
	if want := len(data) - len(`{"done": 2, "to`); n != want {
		t.Fatalf("consumed %d, want %d: the partial trailing line must wait for the next read", n, want)
	}
	if p.Percent == nil || *p.Percent != 10 {
		t.Fatalf("percent = %v", p.Percent)
	}
	// The rest of the partial line arrives later.
	ingestProgress(p, []byte(`{"done": 2, "total": 10}`+"\n"), t0.Add(time.Second))
	if p.Done != 2 || len(p.Points) != 2 {
		t.Fatalf("after completion: %+v", p)
	}
}

func TestIngestProgressRejectsNonFiniteAndOverlongLines(t *testing.T) {
	p := &offloadProgress{}
	long := strings.Repeat("x", progressMaxLineBytes+10)
	n := ingestProgress(p, []byte(long), t0)
	if n != len(long) || p.InvalidLines != 1 {
		t.Fatalf("overlong partial line: consumed %d invalid %d", n, p.InvalidLines)
	}
	ingestProgress(p, []byte(`{"done": 1e999}`+"\n"), t0)
	if len(p.Points) != 0 {
		t.Fatalf("non-finite done accepted: %+v", p.Points)
	}
}

// feed simulates a job reporting at the given (seconds, done) points and
// evaluates after each one, collecting the transitions that would raise a
// notice.
func feed(p *offloadProgress, pol progressPolicy, total float64, series [][2]float64) []string {
	var notices []string
	for _, pt := range series {
		at := t0.Add(time.Duration(pt[0] * float64(time.Second)))
		ingestProgress(p, []byte(line(pt[1], total)), at)
		if tr := evaluateProgress(p, at, pol); tr != "" {
			notices = append(notices, tr)
		}
	}
	return notices
}

func linearSeries(from, to, every, rate, start float64) [][2]float64 {
	var out [][2]float64
	for s := from; s <= to; s += every {
		out = append(out, [2]float64{s, start + rate*(s-from)})
	}
	return out
}

func TestEvaluateProgressRateAndETA(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	feed(p, pol, 1000, linearSeries(0, 600, 10, 0.5, 0))
	if math.Abs(p.RateShort-0.5) > 1e-9 || math.Abs(p.RateLong-0.5) > 1e-9 || math.Abs(p.RateEarly-0.5) > 1e-9 {
		t.Fatalf("rates short=%v long=%v early=%v, want 0.5", p.RateShort, p.RateLong, p.RateEarly)
	}
	if p.ETASeconds == nil || math.Abs(*p.ETASeconds-1400) > 1e-6 {
		t.Fatalf("eta = %v, want (1000-300)/0.5 = 1400", p.ETASeconds)
	}
	if p.Trend != progressTrendSteady {
		t.Fatalf("trend = %q, want steady", p.Trend)
	}
	if math.Abs(p.RateSlope) > 1e-6 {
		t.Fatalf("slope = %v, want 0 for a constant rate", p.RateSlope)
	}
	if p.TypicalIntervalSeconds != 10 {
		t.Fatalf("typical interval = %v", p.TypicalIntervalSeconds)
	}
}

func TestEvaluateProgressWidensWindowsForSparseUpdates(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	// Twenty-minute steps exceed both default windows. Just before the
	// next report, the rate should reflect several steps, not drop to zero
	// (or trigger a slowdown notice because of the normal reporting gap).
	const step = 20 * time.Minute
	const total = 1000
	feed(p, pol, total, linearSeries(0, 8*step.Seconds(), step.Seconds(), 1.0/60, 0))
	last := t0.Add(8 * step)
	for gap := time.Minute; gap < step; gap += time.Minute {
		if notice := evaluateProgress(p, last.Add(gap), pol); notice != "" || p.Trend != progressTrendSteady {
			t.Fatalf("at %v: trend=%q notice=%q, want steady", gap, p.Trend, notice)
		}
		wantShort := (1 - float64(gap)/float64(4*step)) / 60
		wantLong := (1 - float64(gap)/float64(8*step)) / 60
		if math.Abs(p.RateShort-wantShort) > 1e-9 || math.Abs(p.RateLong-wantLong) > 1e-9 {
			t.Fatalf("at %v: short=%v long=%v, want %v and %v", gap, p.RateShort, p.RateLong, wantShort, wantLong)
		}
		if wantETA := (total - p.Done) / wantShort; p.ETASeconds == nil || math.Abs(*p.ETASeconds-wantETA) > 1e-6 {
			t.Fatalf("at %v: ETA must use the widened short window (want %v seconds)", gap, wantETA)
		}
	}
	if notice := evaluateProgress(p, last.Add(5*step-time.Second), pol); notice != "" || p.Trend == progressTrendStalled {
		t.Fatalf("stalled before the existing five-interval threshold: trend=%q notice=%q", p.Trend, notice)
	}
	if notice := evaluateProgress(p, last.Add(5*step), pol); notice != progressTrendStalled || p.ETASeconds != nil {
		t.Fatalf("at stall threshold: notice=%q, ETA present=%t; want stalled without ETA", notice, p.ETASeconds != nil)
	}

	// The first advance after a stall cannot give a post-stall rate yet.
	recovery := last.Add(6 * step)
	ingestProgress(p, []byte(line(161, total)), recovery)
	evaluateProgress(p, recovery, pol)
	if p.RateShort != 0 || p.RateLong != 0 || p.ETASeconds != nil {
		t.Fatalf("recovery included pre-stall observations: short=%v long=%v ETA present=%t", p.RateShort, p.RateLong, p.ETASeconds != nil)
	}
	ingestProgress(p, []byte(line(181, total)), recovery.Add(step))
	evaluateProgress(p, recovery.Add(step), pol)
	if math.Abs(p.RateShort-1.0/60) > 1e-9 || math.Abs(p.RateLong-1.0/60) > 1e-9 || p.ETASeconds == nil {
		t.Fatalf("post-stall estimate did not resume: short=%v long=%v ETA present=%t", p.RateShort, p.RateLong, p.ETASeconds != nil)
	}
}

func TestEvaluateProgressShrinksWindowWhenUpdatesBecomeFrequent(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	feed(p, pol, 10000, linearSeries(0, 36000, 1200, 1.0/60, 0))
	feed(p, pol, 10000, linearSeries(36010, 36120, 10, 1, 610))
	if math.Abs(p.RateShort-1) > 1e-9 {
		t.Fatalf("short rate=%v, want 1/s over the most recent two minutes", p.RateShort)
	}
}

func TestEvaluateProgressSlowingIsSustainedAndNotifiedOnce(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	series := linearSeries(0, 600, 10, 1, 0)                          // 10 min at 1/s
	series = append(series, linearSeries(610, 2400, 10, 0.4, 600)...) // then 0.4/s for ~30 min
	notices := feed(p, pol, 10000, series)
	if len(notices) != 1 || notices[0] != progressTrendSlowing {
		t.Fatalf("notices = %v, want exactly one slowing", notices)
	}
	if p.Trend != progressTrendSlowing || p.RateSlope >= 0 {
		t.Fatalf("trend=%q slope=%v, want slowing with a negative slope", p.Trend, p.RateSlope)
	}
}

func TestEvaluateProgressDetectsSustainedSlowdownWithSparseUpdates(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	const step = 1200 // seconds
	series := linearSeries(0, 8*step, step, 1, 0)
	series = append(series, linearSeries(9*step, 16*step, step, 0.4, 8.4*step)...)
	if notices := feed(p, pol, 1e6, series); len(notices) != 1 || notices[0] != progressTrendSlowing {
		t.Fatalf("notices = %v, want exactly one sustained slowdown", notices)
	}
	if p.Trend != progressTrendSlowing || math.Abs(p.RateShort-0.4) > 1e-9 {
		t.Fatalf("trend=%q short=%v, want slowing at 0.4/s", p.Trend, p.RateShort)
	}
}

func TestEvaluateProgressBriefDipIsNotSlowing(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	series := linearSeries(0, 600, 10, 1, 0)
	// A 50 s pause, then back to full speed.
	series = append(series, [][2]float64{{610, 600}, {620, 600}, {630, 600}, {640, 600}, {650, 600}}...)
	series = append(series, linearSeries(660, 1500, 10, 1, 610)...)
	if notices := feed(p, pol, 10000, series); len(notices) != 0 {
		t.Fatalf("notices = %v; a dip shorter than the sustain window must not notify", notices)
	}
	if p.Trend != progressTrendSteady {
		t.Fatalf("trend = %q", p.Trend)
	}
}

func TestEvaluateProgressStalledAfterFloorAndOnePerStateChange(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	notices := feed(p, pol, 10000, linearSeries(0, 300, 10, 1, 0))
	// The job keeps writing the same value (alive but not advancing).
	for s := 310.0; s <= 300+11*60; s += 10 {
		at := t0.Add(time.Duration(s) * time.Second)
		ingestProgress(p, []byte(line(300, 10000)), at)
		if tr := evaluateProgress(p, at, pol); tr != "" {
			notices = append(notices, tr)
		}
	}
	if len(notices) != 1 || notices[0] != progressTrendStalled {
		t.Fatalf("notices = %v, want one stalled", notices)
	}
	// It recovers, then stalls again: a new state change, a new notice.
	notices = feed(p, pol, 10000, linearSeries(1000, 1300, 10, 1, 301))
	if p.Trend != progressTrendSteady || len(notices) != 0 {
		t.Fatalf("after recovery trend=%q notices=%v", p.Trend, notices)
	}
	at := t0.Add(1300*time.Second + 11*time.Minute)
	if tr := evaluateProgress(p, at, pol); tr != progressTrendStalled {
		t.Fatalf("second stall transition = %q", tr)
	}
	if tr := evaluateProgress(p, at.Add(time.Minute), pol); tr != "" {
		t.Fatalf("still stalled must not notify again, got %q", tr)
	}
}

func TestEvaluateProgressStallScalesWithTypicalInterval(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	// A job that reports every 5 minutes is not stalled after 11 minutes...
	feed(p, pol, 100, linearSeries(0, 3000, 300, 0.01, 0))
	if tr := evaluateProgress(p, t0.Add(3000*time.Second+11*time.Minute), pol); tr != "" || p.Trend == progressTrendStalled {
		t.Fatalf("slow reporter flagged stalled at 11 min: %q", p.Trend)
	}
	// ...but is after 5 × 5 min.
	if tr := evaluateProgress(p, t0.Add(3000*time.Second+26*time.Minute), pol); tr != progressTrendStalled {
		t.Fatalf("transition = %q, want stalled after 5× typical interval", tr)
	}
}

func TestEvaluateProgressCompleteAndUnknown(t *testing.T) {
	p := &offloadProgress{}
	pol := defaultProgressPolicy()
	feed(p, pol, 10, [][2]float64{{0, 0}})
	if p.Trend != progressTrendUnknown {
		t.Fatalf("one point trend = %q", p.Trend)
	}
	feed(p, pol, 10, [][2]float64{{10, 5}, {20, 10}})
	if p.Trend != progressTrendComplete || p.ETASeconds != nil {
		t.Fatalf("complete trend=%q eta=%v", p.Trend, p.ETASeconds)
	}
	if evaluateProgress(nil, t0, pol) != "" {
		t.Fatal("nil progress must be a no-op")
	}
}

func TestProgressPointsStayBounded(t *testing.T) {
	p := &offloadProgress{}
	for i := 0; i < 5000; i++ {
		ingestProgress(p, []byte(line(float64(i), 0)), t0.Add(time.Duration(i)*time.Second))
	}
	if len(p.Points) > progressMaxPoints {
		t.Fatalf("points = %d", len(p.Points))
	}
	if p.Points[0].Done != 0 || p.Points[len(p.Points)-1].Done != 4999 {
		t.Fatalf("downsampling dropped the baseline or the newest point: first=%v last=%v", p.Points[0], p.Points[len(p.Points)-1])
	}
}
