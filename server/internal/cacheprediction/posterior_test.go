package cacheprediction

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"math"
	"strconv"
	"testing"
	"time"
)

func compare(t *testing.T, a, b Posterior, tolerance float64) {
	t.Helper()
	for i, v := range a.Cells {
		if math.Abs(v.Weight-b.Cells[i].Weight) > tolerance {
			t.Fatalf("cell %d differs: %g %g", i, v.Weight, b.Cells[i].Weight)
		}
	}
}
func TestReplayCorrectionsAndOrder(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"codex", "model"}
	rows := []Observation{{"1", "s1", path, now, 30, true, 1}, {"2", "s1", path, now, 3600, false, 0}, {"3", "s2", path, now, 7200, false, 0}, {"4", "s3", Path{"codex", "other"}, now, 50, true, 1}}
	for _, halfLife := range []time.Duration{0, 24 * time.Hour} {
		incremental := New(.5, 1, halfLife)
		rows[0].At = now.Add(-72 * time.Hour)
		for i := range rows {
			incremental.Sync(rows[:i+1])
		}
		final := New(.5, 1, halfLife)
		final.Sync([]Observation{rows[3], rows[1], rows[0], rows[2], rows[2]})
		compare(t, incremental.Posterior(path, now), final.Posterior(path, now), 1e-12)
		rows[1].Hit = true
		incremental.Sync(rows[1:])
		final = New(.5, 1, halfLife)
		final.Sync(rows[1:])
		compare(t, incremental.Posterior(path, now), final.Posterior(path, now), 1e-12)
	}
}
func TestPosteriorForecastAndResolution(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"codex", "model"}
	rows := []Observation{{"1", "a", path, now, 60, true, 1}, {"2", "b", path, now, 3600, true, 1}, {"3", "c", path, now, 7200, false, 0}, {"4", "d", path, now, 14400, false, 0}}
	coarse, fine := New(.25, 1, 0), New(.125, 1, 0)
	coarse.Sync(rows)
	fine.Sync(rows)
	pc, pf := coarse.Posterior(path, now), fine.Posterior(path, now)
	mass := 0.
	for _, c := range pc.Cells {
		if math.Abs(c.A) > 15.99 || c.B < math.Exp(-5.99) || c.B > math.Exp(4.99) {
			mass += c.Weight
		}
	}
	if mass > .001 {
		t.Fatalf("grid boundary mass=%g", mass)
	}
	for _, seconds := range []float64{60, 3600, 14400} {
		a, b := pc.Predict(seconds), pf.Predict(seconds)
		if math.Abs(a.P-b.P) > .01 || math.Abs(a.Q-b.Q) > .06 {
			t.Fatalf("resolution: %+v %+v", a, b)
		}
		if a.Lower > a.Upper || a.P < 0 || a.P > 1 || a.Confidence < .5 {
			t.Fatal(a)
		}
	}
	if pc.Predict(60).P <= pc.Predict(14400).P {
		t.Fatal("expected decreasing curve")
	}
	prior := coarse.Posterior(Path{"new", "new"}, now)
	if prior.Samples != 0 || !prior.PriorOnly || !prior.PriorDominant || !prior.Predict(3600).OutsideRange {
		t.Fatal("unobserved path")
	}
}
func TestForgetting(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"p", "m"}
	rows := []Observation{{"1", "a", path, now.Add(-30 * 24 * time.Hour), 3600, true, 1}, {"2", "b", path, now, 3600, false, 0}}
	stable, drift := New(.25, 1, 0), New(.25, 1, 24*time.Hour)
	stable.Sync(rows)
	drift.Sync(rows)
	if drift.Posterior(path, now).Predict(3600).P >= stable.Posterior(path, now).Predict(3600).P {
		t.Fatal("old observations should lose weight")
	}
}

func TestCompactPosteriorPersonalization(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"p", "m"}
	engine := New(.125, 1, 7*24*time.Hour)
	engine.FadeParentPrior()
	rows := []Observation{{"1", "a", path, now, 60, true, 1}, {"2", "a", path, now, 7200, false, 0}, {"3", "b", path, now, 3600, true, 1}, {"4", "b", path, now, 86400, false, 0}, {"5", "c", Path{"p", "other"}, now, 300, true, 1}}
	engine.Sync(rows)
	base := engine.Posterior(path, now)
	support := map[int]bool{}
	for _, s := range []string{"a", "b"} {
		engine.Personalize(base, path, s, now).RetainSupport(support)
	}
	packed := base.Pack(support)
	data, err := base64.StdEncoding.DecodeString(packed.GridWeights)
	if err != nil {
		t.Fatal(err)
	}
	unzip, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(unzip)
	if err != nil {
		t.Fatal(err)
	}
	unzip.Close()
	reader := bytes.NewReader(raw)
	decoded := Posterior{Step: base.Step, Samples: base.Samples, MinSeconds: base.MinSeconds, MaxSeconds: base.MaxSeconds}
	index, prior1, prior2, prior3, run := 0, int64(0), int64(0), int64(0), 0
	nB := int(math.Round(11/base.Step)) + 1
	for reader.Len() > 0 {
		gap, err := binary.ReadUvarint(reader)
		if err != nil {
			t.Fatal(err)
		}
		delta, err := binary.ReadVarint(reader)
		if err != nil {
			t.Fatal(err)
		}
		index += int(gap)
		if gap != 1 || index%nB == 0 {
			run = 0
		}
		prediction := int64(0)
		switch run {
		case 1:
			prediction = prior1
		case 2:
			prediction = 2*prior1 - prior2
		default:
			if run >= 3 {
				prediction = 3*prior1 - 3*prior2 + prior3
			}
		}
		log := prediction + delta
		decoded.Cells = append(decoded.Cells, Cell{A: -16 + float64(index/nB)*base.Step, B: math.Exp(-6 + float64(index%nB)*base.Step)})
		decoded.logWeights = append(decoded.logWeights, float64(log)/1e7)
		prior1, prior2, prior3 = log, prior1, prior2
		run++
	}
	decoded.normalize()
	for _, session := range []string{"", "a", "b"} {
		personalized := decoded
		personalized.Cells = append([]Cell(nil), decoded.Cells...)
		personalized.logWeights = append([]float64(nil), decoded.logWeights...)
		for _, e := range engine.SessionEvidence(path, session, now) {
			sign := -1.
			if e.Hit {
				sign = 1
			}
			for i, c := range personalized.Cells {
				personalized.logWeights[i] += e.Weight * logSigmoid(sign*(c.A-c.B*e.LogGap))
			}
		}
		personalized.normalize()
		full := engine.Personalize(base, path, session, now)
		for _, seconds := range []float64{1, 60, 300, 1800, 3600, 7200, 86400} {
			a, b := full.Predict(seconds), personalized.Predict(seconds)
			for _, diff := range []float64{a.P - b.P, a.Q - b.Q, a.Lower - b.Lower, a.Upper - b.Upper} {
				if math.Abs(diff) > 1e-6 {
					t.Fatalf("packed posterior differs: session=%q seconds=%g difference=%g", session, seconds, diff)
				}
			}
		}
	}
}

func TestSparseForecastMatchesFullSupport(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"p", "m"}
	e := New(.125, 1, 7*24*time.Hour)
	e.FadeParentPrior()
	rows := []Observation{
		{"1", "a", path, now, 60, true, 1}, {"2", "a", path, now, 7200, false, 0},
		{"3", "b", path, now, 3600, true, 1}, {"4", "b", path, now, 86400, false, 0},
		{"5", "c", Path{"p", "other"}, now, 300, true, 1},
	}
	e.Sync(rows)
	base := e.Posterior(path, now)
	for _, session := range []string{"", "a", "b"} {
		full := e.Personalize(base, path, session, now)
		sparse, indices := e.SparseForecast(base, path, session, now)
		want := map[int]bool{}
		full.RetainSupport(want)
		if len(indices) != len(want) || len(sparse.Cells) != len(indices) {
			t.Fatalf("support differs: %d vs %d", len(indices), len(want))
		}
		for _, i := range indices {
			if !want[i] {
				t.Fatal("personalized support missing")
			}
		}
		for _, gap := range []float64{1, 60, 3600, 86400, 604800} {
			a, b := full.Predict(gap), sparse.Predict(gap)
			for _, diff := range []float64{a.P - b.P, a.Q - b.Q, a.Lower - b.Lower, a.Upper - b.Upper} {
				if math.Abs(diff) > 1e-10 {
					t.Fatalf("sparse forecast difference=%g", diff)
				}
			}
			for i, v := range a.MidpointSeconds {
				if math.Abs(math.Log(v/b.MidpointSeconds[i])) > 1e-9 {
					t.Fatalf("midpoint differs: %g %g", v, b.MidpointSeconds[i])
				}
			}
		}
	}
}

// Same model and session for the dense reference path and sparse request path.
func BenchmarkCacheForecastDenseAndSparse(b *testing.B) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"p", "m"}
	engine := New(.125, 1, 7*24*time.Hour)
	engine.FadeParentPrior()
	rows := make([]Observation, 400)
	for i := range rows {
		gap := float64(60 + i*30)
		rows[i] = Observation{ID: strconv.Itoa(i), Session: strconv.Itoa(i % 40), Path: path, At: now.Add(-time.Duration(i) * time.Minute), Seconds: gap, Hit: gap < 6000, Ratio: .5}
	}
	engine.Sync(rows)
	base := engine.Posterior(path, now)
	dense := engine.Personalize(base, path, "0", now)
	sparse, _ := engine.SparseForecast(base, path, "0", now)
	b.Run("dense_personalize", func(b *testing.B) {
		for b.Loop() {
			_ = engine.Personalize(base, path, "0", now)
		}
	})
	b.Run("dense_retain", func(b *testing.B) {
		for b.Loop() {
			dense.RetainSupport(map[int]bool{})
		}
	})
	b.Run("dense_predict", func(b *testing.B) {
		for b.Loop() {
			_ = dense.Predict(7200)
		}
	})
	b.Run("sparse_personalize_and_retain", func(b *testing.B) {
		for b.Loop() {
			_, _ = engine.SparseForecast(base, path, "0", now)
		}
	})
	b.Run("sparse_predict", func(b *testing.B) {
		for b.Loop() {
			_ = sparse.Predict(7200)
		}
	})
}

func TestFastGridAndUniformQuantilesMatchReference(t *testing.T) {
	e := New(.125, 1, 0)
	for _, gap := range []float64{1, 60, 3600, 86400, 604800} {
		for _, sign := range []float64{-1, 1} {
			got := make([]float64, len(e.grid))
			e.accumulateLikelihood(got, x(gap), sign, 1)
			for i, c := range e.grid {
				want := logSigmoid(sign * (c.A - c.B*x(gap)))
				if math.Abs(got[i]-want) > 1e-12 {
					t.Fatalf("likelihood mismatch: %g %g", got[i], want)
				}
			}
		}
	}
	values := []interval{{-40, -39.875, .08}, {-.5, -.375, .5}, {0, .125, .3}, {20, 20.125, .12}}
	want := mixtureQuantiles(values, .05, .95)
	lo, hi := uniformQuantiles(values)
	if math.Abs(logistic(lo)-logistic(want[0])) > 1e-8 || math.Abs(logistic(hi)-logistic(want[1])) > 1e-8 {
		t.Fatal("uniform quantile mismatch")
	}
}

func TestCanceledReconciliationPreservesSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	path := Path{"p", "m"}
	engine := New(.125, 1, 0)
	rows := []Observation{{"1", "a", path, now, 60, true, 1}}
	engine.Sync(rows)
	before := engine.Posterior(path, now)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := engine.SyncContext(ctx, nil); err == nil {
		t.Fatal("canceled reconciliation succeeded")
	}
	compare(t, before, engine.Posterior(path, now), 1e-12)
}
