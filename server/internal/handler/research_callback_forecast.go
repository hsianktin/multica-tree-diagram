package handler

import (
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	researchCallbackHorizon = 30 * time.Minute
	researchCallbackHistory = 14 * 24 * time.Hour
	researchCallbackSamples = 20
)

var callbackWindows = [...]time.Duration{5 * time.Minute, 15 * time.Minute, researchCallbackHorizon}

// A callback journey contains only timestamps recorded by Multica. Available
// is when the input entered the recipient's queue, not when the source ended.
type callbackJourney struct {
	id, queue                                      string
	created, dispatched, started, ended, available time.Time
}

type callbackWindowEstimate struct {
	Minutes    int     `json:"minutes"`
	AtLeastOne float64 `json:"at_least_one"`
	AtLeastTwo float64 `json:"at_least_two"`
}

type callbackEstimate struct {
	Samples int                      `json:"samples"`
	Windows []callbackWindowEstimate `json:"windows,omitempty"`
	// Missing quantiles are right-censored past 30 minutes or lack a fit.
	P50Seconds *int64 `json:"p50_seconds,omitempty"`
	P90Seconds *int64 `json:"p90_seconds,omitempty"`
}

func (estimate callbackEstimate) LogValue() slog.Value {
	attrs := []slog.Attr{slog.Int("samples", estimate.Samples)}
	if len(estimate.Windows) == 0 {
		return slog.GroupValue(append(attrs, slog.Bool("known", false))...)
	}
	attrs = append(attrs, slog.Bool("known", true))
	for _, window := range estimate.Windows {
		attrs = append(attrs, slog.Group(strconv.Itoa(window.Minutes)+"m",
			slog.Float64("at_least_one", window.AtLeastOne), slog.Float64("at_least_two", window.AtLeastTwo)))
	}
	if estimate.P50Seconds != nil {
		attrs = append(attrs, slog.Int64("p50_seconds", *estimate.P50Seconds))
	}
	if estimate.P90Seconds != nil {
		attrs = append(attrs, slog.Int64("p90_seconds", *estimate.P90Seconds))
	}
	return slog.GroupValue(attrs...)
}

type callbackCohort struct {
	shape string
	runs  []callbackJourney
}

func callbackCohortAt(at time.Time, journeys []callbackJourney) callbackCohort {
	queues := make(map[string][]string)
	seen := make(map[string]bool)
	var cohort callbackCohort
	for _, run := range journeys {
		if run.id == "" || seen[run.id] || run.created.IsZero() || run.created.After(at) ||
			(!run.available.IsZero() && !run.available.After(at)) {
			continue
		}
		stage, since := "queued", run.created
		if !run.ended.IsZero() && !run.ended.After(at) {
			// Terminal work can still be waiting for callback routing.
			if at.Sub(run.ended) >= researchCallbackHorizon {
				continue
			}
			stage, since = "terminal", run.ended
		} else if !run.started.IsZero() && !run.started.After(at) {
			stage, since = "running", run.started
		} else if !run.dispatched.IsZero() && !run.dispatched.After(at) {
			stage, since = "dispatched", run.dispatched
		}
		seen[run.id] = true
		cohort.runs = append(cohort.runs, run)
		queue := run.queue
		if queue == "" {
			queue = run.id
		}
		elapsed := at.Sub(since)
		age := slices.IndexFunc(callbackWindows[:], func(window time.Duration) bool { return elapsed < window })
		queues[queue] = append(queues[queue], stage+strconv.Itoa(age))
	}

	// Keep each shared queue's joint state. Combining marginal probabilities
	// would erase the clustering seen when a worker delivers a batch.
	groups := make([]string, 0, len(queues))
	for _, jobs := range queues {
		slices.Sort(jobs)
		groups = append(groups, strings.Join(jobs, ","))
	}
	slices.Sort(groups)
	cohort.shape = strings.Join(groups, "|")
	return cohort
}

func callbackArrivals(cohort callbackCohort, at time.Time) []time.Duration {
	var arrivals []time.Duration
	for _, run := range cohort.runs {
		if d := run.available.Sub(at); d > 0 && d <= researchCallbackHorizon {
			arrivals = append(arrivals, d)
		}
	}
	slices.Sort(arrivals)
	return arrivals
}

// Fit from disjoint, mature lookback windows in the same lane. Repeated
// checkpoints of the same runs do not count as independent samples, and the
// live cohort contributes no training outcomes.
func forecastCallbacks(now, since time.Time, journeys []callbackJourney) callbackEstimate {
	// Without any recorded delivery there is no evidence that the lane's
	// historical source was instrumented. Avoid treating missing history as
	// a measured zero-arrival rate.
	if !slices.ContainsFunc(journeys, func(j callbackJourney) bool {
		return !j.available.IsZero() && !j.available.After(now)
	}) {
		return callbackEstimate{}
	}
	current := callbackCohortAt(now, journeys)
	if len(current.runs) == 0 {
		return callbackEstimate{}
	}

	seen := make(map[string]bool)
	for _, run := range current.runs {
		seen[run.id] = true
	}
	var samples [][]time.Duration
	for at := now.Add(-researchCallbackHorizon); !at.Before(since); at = at.Add(-researchCallbackHorizon) {
		cohort := callbackCohortAt(at, journeys)
		if cohort.shape != current.shape || slices.ContainsFunc(cohort.runs, func(run callbackJourney) bool { return seen[run.id] }) {
			continue
		}
		for _, run := range cohort.runs {
			seen[run.id] = true
		}
		samples = append(samples, callbackArrivals(cohort, at))
	}
	estimate := callbackEstimate{Samples: len(samples)}
	if estimate.Samples < researchCallbackSamples {
		return estimate
	}
	for _, window := range callbackWindows {
		row := callbackWindowEstimate{Minutes: int(window / time.Minute)}
		for _, arrivals := range samples {
			if len(arrivals) > 0 && arrivals[0] <= window {
				row.AtLeastOne++
			}
			if len(arrivals) > 1 && arrivals[1] <= window {
				row.AtLeastTwo++
			}
		}
		row.AtLeastOne /= float64(estimate.Samples)
		row.AtLeastTwo /= float64(estimate.Samples)
		estimate.Windows = append(estimate.Windows, row)
	}
	var first []time.Duration
	for _, arrivals := range samples {
		if len(arrivals) > 0 {
			first = append(first, arrivals[0])
		}
	}
	slices.Sort(first)
	quantile := func(percent int) *int64 {
		rank := (estimate.Samples*percent + 99) / 100
		if rank > len(first) {
			return nil
		}
		seconds := int64((first[rank-1] + time.Second - 1) / time.Second)
		return &seconds
	}
	estimate.P50Seconds = quantile(50)
	estimate.P90Seconds = quantile(90)
	return estimate
}

type callbackReplayWindow struct {
	Samples  int     `json:"samples"`
	BrierOne float64 `json:"brier_one"`
	BrierTwo float64 `json:"brier_two"`
}

func replayCallbacks(end, since time.Time, journeys []callbackJourney) [3]callbackReplayWindow {
	var result [3]callbackReplayWindow
	first := end.Add(-24 * time.Hour)
	for at := first; !at.Add(researchCallbackHorizon).After(end); at = at.Add(researchCallbackHorizon) {
		estimate := forecastCallbacks(at, since, journeys)
		if len(estimate.Windows) == 0 {
			continue
		}
		arrivals := callbackArrivals(callbackCohortAt(at, journeys), at)
		for i, window := range callbackWindows {
			one, two := 0.0, 0.0
			if len(arrivals) > 0 && arrivals[0] <= window {
				one = 1
			}
			if len(arrivals) > 1 && arrivals[1] <= window {
				two = 1
			}
			row := &result[i]
			row.Samples++
			deltaOne := estimate.Windows[i].AtLeastOne - one
			deltaTwo := estimate.Windows[i].AtLeastTwo - two
			row.BrierOne += (deltaOne*deltaOne - row.BrierOne) / float64(row.Samples)
			row.BrierTwo += (deltaTwo*deltaTwo - row.BrierTwo) / float64(row.Samples)
		}
	}
	return result
}
