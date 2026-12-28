// Replay pre-request predictions using only observations whose tasks had ended.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/multica-ai/multica/server/internal/cacheprediction"
)

type sample struct {
	Session                 int
	Minutes, At, End, Ratio float64
	TaskID                  string  `json:"task_id"`
	FirstAt                 float64 `json:"first_at"`
	PreviousAt              float64 `json:"previous_at"`
}
type sampleRow struct {
	sample
	cacheprediction.Path
}
type score struct {
	BaselineBrier   float64        `json:"baseline_brier"`
	BaselineLogLoss float64        `json:"baseline_log_loss"`
	N               int            `json:"n"`
	Brier           float64        `json:"brier"`
	LogLoss         float64        `json:"log_loss"`
	PBins           [10][3]float64 `json:"p_bins"`
	QBins           [5][3]float64  `json:"q_bins"`
}

func main() {
	request := flag.Bool("request", true, "use request gap")
	halfLife := flag.Float64("half-life-days", 0, "forgetting half-life")
	slope := flag.Float64("slope-sd", 1, "log slope prior standard deviation")
	local := flag.Bool("local", false, "additional target-session evidence")
	wireAudit := flag.Bool("wire-audit", false, "measure packed grid support across historical sessions")
	audit := flag.Bool("audit", false, "compare final grid against half-step grid")
	fadeParent := flag.Bool("fade-parent", false, "fade parent likelihood as own effective sample grows")
	noParent := flag.Bool("no-parent", false, "remove upper level likelihood")
	step := flag.Float64("step", .25, "grid step")
	flag.Parse()
	var input struct {
		Routes []struct {
			cacheprediction.Path
			Samples []sample
		}
	}
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		panic(err)
	}
	var rows []sampleRow
	for _, r := range input.Routes {
		for _, s := range r.Samples {
			rows = append(rows, sampleRow{s, r.Path})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].At < rows[j].At })
	ended := append([]sampleRow(nil), rows...)
	sort.Slice(ended, func(i, j int) bool { return ended[i].End < ended[j].End })
	engine := cacheprediction.New(*step, *slope, time.Duration(*halfLife*24)*time.Hour)
	if *noParent {
		engine.DisableParentPrior()
	}
	if *fadeParent {
		engine.FadeParentPrior()
	}
	scores := map[string]*score{}
	history := make([]cacheprediction.Observation, 0, len(rows))
	j := 0
	millis := func(v float64) time.Time { return time.UnixMilli(int64(v)) }
	gap := func(r sampleRow, prediction bool) float64 {
		if *request {
			at := r.FirstAt
			if prediction {
				at = r.At
			}
			return math.Max(1, (at-r.PreviousAt)/1000)
		}
		return r.Minutes * 60
	}
	if *audit || *wireAudit {
		paths := map[cacheprediction.Path]bool{}
		for _, v := range rows {
			paths[v.Path] = true
			history = append(history, cacheprediction.Observation{ID: v.TaskID, Session: strconv.Itoa(v.Session), Path: v.Path, At: millis(v.End), Seconds: gap(v, false), Hit: v.Ratio >= .5, Ratio: v.Ratio})
		}
		now := millis(ended[len(ended)-1].End)
		if *wireAudit {
			engine.Sync(history)
			retained := map[cacheprediction.Path]map[int]bool{}
			base := map[cacheprediction.Path]cacheprediction.Posterior{}
			sessions := map[string]sampleRow{}
			for _, r := range rows {
				sessions[r.Provider+"/"+r.Model+"/"+strconv.Itoa(r.Session)] = r
			}
			for _, r := range sessions {
				p, ok := base[r.Path]
				if !ok {
					p = engine.Posterior(r.Path, now)
					base[r.Path] = p
				}
				local := engine.Personalize(p, r.Path, strconv.Itoa(r.Session), now)
				if retained[r.Path] == nil {
					retained[r.Path] = map[int]bool{}
				}
				local.RetainSupport(retained[r.Path])
			}
			bytes := 0
			for path, p := range base {
				packed := p.Pack(retained[path])
				bytes += len(packed.GridWeights)
			}
			fmt.Printf("models=%d sessions=%d packed_grid_bytes=%d\n", len(base), len(sessions), bytes)
			return
		}

		fine := cacheprediction.New(*step/2, *slope, time.Duration(*halfLife*24)*time.Hour)
		if *fadeParent {
			fine.FadeParentPrior()
		}
		if *noParent {
			fine.DisableParentPrior()
		}
		startWall := time.Now()
		engine.Sync(history)
		fmt.Fprintln(os.Stderr, "cold posterior reconciliation:", time.Since(startWall))
		startWall = time.Now()
		engine.Sync(history)
		fmt.Fprintln(os.Stderr, "unchanged reconciliation:", time.Since(startWall))
		startWall = time.Now()
		known := map[string]sampleRow{}
		for _, r := range rows {
			known[r.Provider+"/"+r.Model+"/"+strconv.Itoa(r.Session)] = r
		}
		posteriors := map[cacheprediction.Path]cacheprediction.Posterior{}
		for _, r := range known {
			p, ok := posteriors[r.Path]
			if !ok {
				p = engine.Posterior(r.Path, now)
				posteriors[r.Path] = p
			}
			p = engine.Personalize(p, r.Path, strconv.Itoa(r.Session), now)
			_ = p.Predict(gap(r, true))
		}
		fmt.Fprintln(os.Stderr, "session forecasts:", len(known), time.Since(startWall))
		fine.Sync(history)
		incremental := cacheprediction.New(*step, *slope, time.Duration(*halfLife*24)*time.Hour)
		if *fadeParent {
			incremental.FadeParentPrior()
		}
		if *noParent {
			incremental.DisableParentPrior()
		}
		for end := 32; end < len(history); end += 32 {
			incremental.Sync(history[:end])
		}
		incremental.Sync(history)
		result := map[string]map[string]float64{}
		for path := range paths {
			p, q := engine.Posterior(path, now), fine.Posterior(path, now)
			maxWeightDiff := 0.
			inc := incremental.Posterior(path, now)
			for i, c := range p.Cells {
				maxWeightDiff = math.Max(maxWeightDiff, math.Abs(c.Weight-inc.Cells[i].Weight))
			}
			edge := 0.
			for _, c := range p.Cells {
				if math.Abs(c.A) >= 15.99 || c.B <= math.Exp(-5.99) || c.B >= math.Exp(4.99) {
					edge += c.Weight
				}
			}
			maxP, maxQ, maxInterval, maxMidpoint := 0., 0., 0., 0.
			for _, seconds := range []float64{1, 60, 300, 1800, 3600, 7200, 14400, 86400, 604800} {
				a, b := p.Predict(seconds), q.Predict(seconds)
				maxP = math.Max(maxP, math.Abs(a.P-b.P))
				maxQ = math.Max(maxQ, math.Abs(a.Q-b.Q))
				maxInterval = math.Max(maxInterval, math.Max(math.Abs(a.Lower-b.Lower), math.Abs(a.Upper-b.Upper)))
				for i := range a.MidpointSeconds {
					maxMidpoint = math.Max(maxMidpoint, math.Abs(math.Log(math.Max(1, a.MidpointSeconds[i]))-math.Log(math.Max(1, b.MidpointSeconds[i]))))
				}
			}
			result[path.Provider+"/"+path.Model] = map[string]float64{"edge_mass": edge, "max_p_error": maxP, "max_q_error": maxQ, "max_interval_error": maxInterval, "max_log_midpoint_error": maxMidpoint, "max_weight_diff": maxWeightDiff}
		}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			panic(err)
		}
		fmt.Println(string(data))
		return
	}
	for _, r := range rows {
		changed := false
		for j < len(ended) && ended[j].End < r.At {
			v := ended[j]
			j++
			history = append(history, cacheprediction.Observation{ID: v.TaskID, Session: strconv.Itoa(v.Session), Path: v.Path, At: millis(v.End), Seconds: gap(v, false), Hit: v.Ratio >= .5, Ratio: v.Ratio})
			changed = true
		}
		if changed {
			engine.Sync(history)
		}
		session := ""
		if *local {
			session = strconv.Itoa(r.Session)
		}
		p := engine.PosteriorForSession(r.Path, session, millis(r.At))
		hits := 0
		for _, bin := range p.Measured {
			hits += bin[1]
		}
		baseline := (float64(hits) + 1) / (float64(p.Samples) + 2)
		mean, q := p.MeanAndQ(gap(r, true))
		y := 0.
		if r.Ratio >= .5 {
			y = 1
		}
		key := r.Provider + "/" + r.Model
		if scores[key] == nil {
			scores[key] = &score{}
		}
		for _, s := range []*score{scores[key]} {
			s.N++
			s.Brier += (mean - y) * (mean - y)
			mean = math.Max(1e-12, math.Min(1-1e-12, mean))
			s.LogLoss -= y*math.Log(mean) + (1-y)*math.Log1p(-mean)
			s.BaselineBrier += (baseline - y) * (baseline - y)
			s.BaselineLogLoss -= y*math.Log(baseline) + (1-y)*math.Log1p(-baseline)
			bin := int(math.Min(4, q*5))
			s.QBins[bin][0]++
			s.QBins[bin][1] += q
			s.QBins[bin][2] += y
			pb := int(math.Min(9, mean*10))
			s.PBins[pb][0]++
			s.PBins[pb][1] += mean
			s.PBins[pb][2] += y
		}
	}
	for _, s := range scores {
		s.Brier /= float64(s.N)
		s.LogLoss /= float64(s.N)
		s.BaselineBrier /= float64(s.N)
		s.BaselineLogLoss /= float64(s.N)
	}
	data, err := json.MarshalIndent(scores, "", "  ")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
}
