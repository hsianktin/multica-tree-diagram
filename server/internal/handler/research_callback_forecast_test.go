package handler

import (
	"math"
	"testing"
	"time"
)

func TestForecastCallbacksJointWindowsAndCensoring(t *testing.T) {
	minute := time.Minute
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	pair := func(at time.Time, queue, left, right string) []callbackJourney {
		return []callbackJourney{
			{id: left, queue: queue, created: at.Add(-4 * minute), started: at.Add(-3 * minute)},
			{id: right, queue: queue, created: at.Add(-4 * minute), started: at.Add(-3 * minute)},
		}
	}
	input := pair(now, "shared", "live1", "live2")
	// Half the historical cohorts delivered two simultaneous callbacks.
	// Independent marginals would put the two-arrival probability at 0.25.
	for i := 1; i <= 20; i++ {
		at := now.Add(time.Duration(-i) * time.Hour)
		jobs := pair(at, "old-queue", at.String()+"a", at.String()+"b")
		for j := range jobs {
			jobs[j].ended = at.Add(2 * minute)
			if i%2 == 0 {
				jobs[j].available = at.Add(6 * minute)
			}
		}
		input = append(input, jobs...)
	}
	input = append(input, input[14]) // Retry with the same logical callback ID.
	fitted := forecastCallbacks(now, now.Add(-21*time.Hour), input)
	if fitted.Samples != 20 || len(fitted.Windows) != 3 || fitted.Windows[0].AtLeastOne != 0 ||
		fitted.Windows[1].AtLeastOne != .5 || fitted.Windows[1].AtLeastTwo != .5 ||
		fitted.Windows[2].AtLeastTwo != .5 {
		t.Fatalf("unexpected forecast %+v", fitted)
	}
	if fitted.P50Seconds == nil || *fitted.P50Seconds != 360 || fitted.P90Seconds != nil {
		t.Fatalf("expected uncensored median and censored p90, got %+v", fitted)
	}
	for _, edit := range []func(*callbackJourney){
		func(j *callbackJourney) { j.queue = "other" },
		func(j *callbackJourney) { j.started = now.Add(-11 * minute) },
		func(j *callbackJourney) { j.started = time.Time{} },
	} {
		changed := append([]callbackJourney(nil), input...)
		edit(&changed[0])
		if estimate := forecastCallbacks(now, now.Add(-21*time.Hour), changed); len(estimate.Windows) != 0 {
			t.Fatalf("unseen shared-worker or age group yielded forecast %+v", estimate)
		}
	}
	for i := range input {
		input[i].available = time.Time{}
	}
	if estimate := forecastCallbacks(now, now.Add(-21*time.Hour), input); len(estimate.Windows) != 0 {
		t.Fatalf("missing delivery history yielded a forecast %+v", estimate)
	}
}

func TestCallbackReplayFitsOnlyMaturePast(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	journeys := make([]callbackJourney, 0, 40)
	for i := 1; i <= 40; i++ {
		at := now.Add(-time.Duration(i) * time.Hour)
		journeys = append(journeys, callbackJourney{
			id: at.String(), created: at.Add(-2 * time.Minute), started: at.Add(-time.Minute),
			ended: at.Add(time.Minute), available: at.Add(4 * time.Minute),
		})
	}
	replay := replayCallbacks(now, now.Add(-41*time.Hour), journeys)
	for _, window := range replay {
		if window.Samples != 20 || math.Abs(window.BrierOne) > 1e-10 || window.BrierTwo != 0 {
			t.Fatalf("expected 20 perfect held-out predictions, got %+v", window)
		}
	}
	noFit := forecastCallbacks(now.Add(-35*time.Hour), now.Add(-41*time.Hour), journeys)
	if len(noFit.Windows) != 0 {
		t.Fatalf("subsequent outcomes leaked into early fit %+v", noFit)
	}
}
