// Package cacheprediction estimates substantial prefix reuse from measured gaps.
package cacheprediction

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"
	"runtime"
	"slices"
	"sort"
	"sync"
	"time"
)

type Path struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}
type Observation struct {
	ID, Session string
	Path        Path
	At          time.Time
	Seconds     float64
	Hit         bool
	Ratio       float64
}
type Cell struct {
	A         float64 `json:"a"`
	B         float64 `json:"b"`
	Weight    float64 `json:"weight"`
	LogWeight float64 `json:"log_weight"`
}

type Posterior struct {
	logWeights       []float64
	sparse           bool
	indices          []int
	geometry         *midpointGeometry
	Step             float64    `json:"step"`
	EffectiveSamples float64    `json:"effective_samples"`
	PriorDominant    bool       `json:"prior_dominant"`
	PriorOnly        bool       `json:"prior_only"`
	LatestAt         *time.Time `json:"latest_at,omitempty"`
	MeasuredRatio    [7][10]int `json:"measured_ratio_bins"`
	Measured         [7][2]int  `json:"measured_gap_bins"`
	Cells            []Cell     `json:"-"`
	GridWeights      string     `json:"grid_weights"`
	Samples          int        `json:"samples"`
	Sessions         int        `json:"sessions"`
	MinSeconds       float64    `json:"min_seconds"`
	MaxSeconds       float64    `json:"max_seconds"`
}
type Estimate struct {
	P               float64    `json:"p"`
	Lower           float64    `json:"lower"`
	Upper           float64    `json:"upper"`
	Q               float64    `json:"q"`
	Confidence      float64    `json:"confidence"`
	MidpointSeconds [3]float64 `json:"midpoint_seconds"`
	OutsideRange    bool       `json:"outside_range"`
}
type group struct {
	session string
	path    Path
}
type batch struct {
	rows       []Observation
	likelihood []float64
}

// Engine is owned by one serialized workspace store. Sync reconciles a durable
// observation snapshot; only changed session/path contributions are recalculated.
type Engine struct {
	grid        []Cell
	prior       []float64
	slopePoints int
	geometry    *midpointGeometry
	step        float64
	groups      map[group]batch
	paths       map[Path][]float64
	halfLife    time.Duration
	noParent    bool
	fadeParent  bool
}

func New(step float64, slopeSD float64, halfLife time.Duration) *Engine {
	e := &Engine{step: step, groups: make(map[group]batch), paths: make(map[Path][]float64), halfLife: halfLife}
	for a := -16.; a <= 16.+1e-8; a += step {
		before := len(e.grid)
		for l := -6.; l <= 5.+1e-8; l += step {
			e.grid = append(e.grid, Cell{A: a, B: math.Exp(l)})
			e.prior = append(e.prior, -0.5*(a*a/9+math.Pow(math.Log(math.Exp(l))/slopeSD, 2)))
		}
		if e.slopePoints == 0 {
			e.slopePoints = len(e.grid) - before
		}
	}
	e.geometry = newMidpointGeometry(e.grid, step)
	return e
}

// DisableParentPrior is used by chronological ablation replay.
func (e *Engine) DisableParentPrior() { e.noParent = true }
func (e *Engine) FadeParentPrior()    { e.fadeParent = true }
func x(seconds float64) float64       { return math.Log(math.Max(1, seconds) / 3600) }
func logistic(z float64) float64      { return 1 / (1 + math.Exp(-z)) }
func logSigmoid(z float64) float64 {
	if z > 0 {
		return -math.Log1p(math.Exp(-z))
	}
	return z - math.Log1p(math.Exp(z))
}

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (e *Engine) decay(at time.Time) float64 {
	if e.halfLife == 0 {
		return 1
	}
	return math.Exp2(float64(at.Sub(epoch)) / float64(e.halfLife))
}
func (e *Engine) Sync(rows []Observation) { _ = e.SyncContext(context.Background(), rows) }

// SyncContext reconciles batches in parallel and allows a disconnected reader to stop.
func (e *Engine) SyncContext(ctx context.Context, rows []Observation) error {
	// A duplicate task ID contributes exactly once.
	unique := make(map[string]Observation, len(rows))
	for _, r := range rows {
		unique[r.ID] = r
	}
	next := make(map[group][]Observation)
	for _, r := range unique {
		k := group{r.Session, r.Path}
		next[k] = append(next[k], r)
	}
	removed := make([]group, 0)
	for k, old := range e.groups {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rr := next[k]
		sort.Slice(rr, func(i, j int) bool { return rr[i].ID < rr[j].ID })
		equal := len(rr) == len(old.rows)
		if equal {
			for i := range rr {
				if rr[i] != old.rows[i] {
					equal = false
					break
				}
			}
		}
		if equal {
			delete(next, k)
			continue
		}
		removed = append(removed, k)
	}
	type pending struct {
		key        group
		rows       []Observation
		likelihood []float64
	}
	work := make([]pending, 0, len(next))
	for k, rr := range next {
		work = append(work, pending{key: k, rows: rr})
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(len(work), runtime.GOMAXPROCS(0), 8) {
		wg.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					continue
				}
				rr := work[i].rows
				sort.Slice(rr, func(i, j int) bool { return rr[i].ID < rr[j].ID })
				l := make([]float64, len(e.grid))
				w := 1 / math.Sqrt(float64(len(rr)))
				for _, r := range rr {
					if ctx.Err() != nil {
						break
					}
					sign := -1.
					if r.Hit {
						sign = 1
					}
					xx, d := x(r.Seconds), w*e.decay(r.At)
					e.accumulateLikelihood(l, xx, sign, d)
				}
				work[i].likelihood = l
			}
		})
	}
dispatch:
	for i := range work {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, k := range removed {
		for i, v := range e.groups[k].likelihood {
			e.paths[k.path][i] -= v
		}
		delete(e.groups, k)
	}
	for _, item := range work {
		k, l := item.key, item.likelihood
		if e.paths[k.path] == nil {
			e.paths[k.path] = make([]float64, len(e.grid))
		}
		for i, v := range l {
			e.paths[k.path][i] += v
		}
		e.groups[k] = batch{item.rows, l}
	}
	activePaths := make(map[Path]bool)
	for k := range e.groups {
		activePaths[k.path] = true
	}
	for path := range e.paths {
		if !activePaths[path] {
			delete(e.paths, path)
		}
	}
	return nil
}

// Grid rows share the same slope. In the finite log-sigmoid band the
// exponential advances by a constant factor as a increases, avoiding one
// transcendental evaluation at every grid point. Outside the band the
// omitted log1p correction is below 2.4e-16.
func (e *Engine) accumulateLikelihood(l []float64, xx, sign, d float64) {
	nB := e.slopePoints
	factor := math.Exp(sign * e.step)
	for j := 0; j < nB; j++ {
		bx := e.grid[j].B * xx
		exponential := 0.
		for i := j; i < len(e.grid); i += nB {
			z := sign * (e.grid[i].A - bx)
			if z < -36 {
				l[i] += d * z
				continue
			}
			if z > 36 {
				continue
			}
			if exponential == 0 {
				exponential = math.Exp(z)
			} else {
				exponential *= factor
			}
			if z > 0 {
				l[i] -= d * math.Log1p(1/exponential)
			} else {
				l[i] += d * (z - math.Log1p(exponential))
			}
		}
	}
}

type LocalEvidence struct {
	LogGap float64 `json:"log_gap"`
	Hit    bool    `json:"hit"`
	Weight float64 `json:"weight"`
}

// SessionEvidence is the compact, time-frozen local likelihood used to
// personalize the model posterior in clients without sending another grid.
func (e *Engine) SessionEvidence(path Path, session string, now time.Time) []LocalEvidence {
	g, ok := e.groups[group{session, path}]
	if !ok {
		return nil
	}
	out := make([]LocalEvidence, 0, len(g.rows))
	scale := 1 / e.decay(now) / math.Sqrt(float64(len(g.rows)))
	for _, r := range g.rows {
		out = append(out, LocalEvidence{LogGap: x(r.Seconds), Hit: r.Hit, Weight: scale * e.decay(r.At)})
	}
	return out
}

func (e *Engine) HasSession(path Path, session string) bool {
	_, ok := e.groups[group{session, path}]
	return ok
}

func (e *Engine) Posterior(path Path, now time.Time) Posterior {
	return e.PosteriorForSession(path, "", now)
}

// PosteriorForSession uses additional fractional evidence from the target
// session to allow its local history to influence the forecast.
func (e *Engine) PosteriorForSession(path Path, session string, now time.Time) Posterior {
	p := Posterior{Step: e.step, geometry: e.geometry, Cells: append([]Cell(nil), e.grid...), logWeights: append([]float64(nil), e.prior...)}
	for k, g := range e.groups {
		if k.path != path {
			continue
		}
		p.Sessions++
		for _, r := range g.rows {
			if p.Samples == 0 || r.Seconds < p.MinSeconds {
				p.MinSeconds = r.Seconds
			}
			p.MaxSeconds = math.Max(p.MaxSeconds, r.Seconds)
			p.Samples++
			if p.LatestAt == nil || r.At.After(*p.LatestAt) {
				at := r.At
				p.LatestAt = &at
			}
			bin := 0
			for _, bound := range []float64{60, 300, 1800, 3600, 21600, 86400} {
				if r.Seconds >= bound {
					bin++
				}
			}
			ratioBin := int(math.Min(9, math.Max(0, r.Ratio*10)))
			p.MeasuredRatio[bin][ratioBin]++
			p.Measured[bin][0]++
			if r.Hit {
				p.Measured[bin][1]++
			}
		}
	}
	// Base prior a ~ N(0,3^2), log b ~ N(0,slopeSD^2).
	// Other models contribute a tempered provider posterior; other providers
	// contribute a weaker workspace posterior. Excluding the target avoids
	// counting the target's observations twice.
	p.PriorOnly = p.Samples == 0
	own, parent := 0., 0.
	for k, g := range e.groups {
		count := 0.
		for _, r := range g.rows {
			count += e.decay(r.At) / e.decay(now)
		}
		count /= math.Sqrt(float64(len(g.rows)))
		if k.path == path {
			own += count
		} else if k.path.Provider == path.Provider {
			parent += .1 * count
		} else {
			parent += .02 * count
		}
	}
	p.EffectiveSamples = own
	parentScale := 1.
	if e.fadeParent {
		parentScale = 1 / (1 + own)
	}
	if e.noParent {
		parentScale = 0
	}
	p.PriorDominant = own < parent*parentScale+1
	scale := 1 / e.decay(now)

	for k, v := range e.paths {
		weight := .02
		if k.Provider == path.Provider {
			weight = .1
		}
		if k == path {
			weight = 1
		} else {
			weight *= parentScale
		}
		factor := weight * scale
		for i, likelihood := range v {
			p.logWeights[i] += factor * likelihood
		}
	}
	p.normalize()
	return e.Personalize(p, path, session, now)
}

// Personalize reuses the already-calculated path posterior.
func (e *Engine) Personalize(p Posterior, path Path, session string, now time.Time) Posterior {
	local := e.groups[group{session, path}].likelihood
	if session == "" || len(local) == 0 {
		return p
	}
	p.Cells = append([]Cell(nil), p.Cells...)
	p.logWeights = append([]float64(nil), p.logWeights...)
	scale := 1 / e.decay(now)
	for i, v := range local {
		p.logWeights[i] += scale * v
	}
	p.normalize()
	return p
}
func (p *Posterior) normalize() {
	maxLog := math.Inf(-1)
	for _, l := range p.logWeights {
		maxLog = math.Max(maxLog, l)
	}
	sum := 0.
	for i := range p.Cells {
		p.Cells[i].Weight = math.Exp(p.logWeights[i] - maxLog)
		sum += p.Cells[i].Weight
	}
	for i := range p.Cells {
		p.Cells[i].Weight /= sum
		p.Cells[i].LogWeight = p.logWeights[i] - maxLog - math.Log(sum)
	}
}

// Each cell integrates over its a interval and uses two-point Gaussian
// quadrature in log b. Quantiles use the resulting continuous mixture.
type interval struct{ lo, hi, weight float64 }

func mixtureCDF(values []interval, x float64) float64 {
	sum := 0.
	for _, v := range values {
		if x >= v.hi {
			sum += v.weight
		} else if x > v.lo {
			sum += v.weight * (x - v.lo) / (v.hi - v.lo)
		}
	}
	return sum
}

// Sweep the piecewise-linear CDF once for all requested quantiles.
func mixtureQuantiles(values []interval, levels ...float64) []float64 {
	type endpoint struct{ at, delta float64 }
	ends := make([]endpoint, 0, 2*len(values))
	for _, v := range values {
		if v.weight <= 0 || v.hi <= v.lo {
			continue
		}
		density := v.weight / (v.hi - v.lo)
		ends = append(ends, endpoint{v.lo, density}, endpoint{v.hi, -density})
	}
	slices.SortFunc(ends, func(a, b endpoint) int { return cmp.Compare(a.at, b.at) })
	result := make([]float64, len(levels))
	if len(ends) == 0 {
		return result
	}
	last, mass, slope := ends[0].at, 0., 0.
	next := 0
	for _, end := range ends {
		increase := math.Max(0, slope) * (end.at - last)
		for next < len(levels) && mass+increase >= levels[next] && slope > 0 {
			result[next] = last + (levels[next]-mass)/slope
			next++
		}
		if next == len(levels) {
			return result
		}
		mass += increase
		slope += end.delta
		last = end.at
	}
	for next < len(levels) {
		result[next] = last
		next++
	}
	return result
}

// Every interval in z has the same width, so one sort orders both
// endpoint streams. Merge them directly rather than sorting twice as many
// endpoint records.
func uniformQuantiles(values []interval) (lower, upper float64) {
	levels := [2]float64{.05, .95}
	result := [2]float64{}
	// In saturated tails probability error is below 1e-9 even at the bound.
	loCDF, hiCDF := mixtureCDF(values, -21), mixtureCDF(values, 21)
	needed := false
	for i, q := range levels {
		switch {
		case loCDF >= q:
			result[i] = -21
		case hiCDF < q:
			result[i] = 21
		default:
			needed = true
			result[i] = math.NaN()
		}
	}
	if !needed {
		return result[0], result[1]
	}
	slices.SortFunc(values, func(a, b interval) int { return cmp.Compare(a.lo, b.lo) })
	left, right := 0, 0
	last, mass, slope := values[0].lo, 0., 0.
	next := 0
	for next < 2 && !math.IsNaN(result[next]) {
		next++
	}
	for (left < len(values) || right < len(values)) && next < 2 {
		var at, delta float64
		if right == len(values) || (left < len(values) && values[left].lo <= values[right].hi) {
			v := values[left]
			at = v.lo
			delta = v.weight / (v.hi - v.lo)
			left++
		} else {
			v := values[right]
			at = v.hi
			delta = -v.weight / (v.hi - v.lo)
			right++
		}
		increase := math.Max(0, slope) * (at - last)
		for next < 2 && slope > 0 && mass+increase >= levels[next] {
			result[next] = last + (levels[next]-mass)/slope
			next++
			for next < 2 && !math.IsNaN(result[next]) {
				next++
			}
		}
		mass += increase
		slope += delta
		last = at
	}
	for next < 2 {
		result[next] = last
		next++
	}
	return result[0], result[1]
}

// Midpoint interval geometry is independent of both observations and elapsed
// time. Pre-sort it once. A sparse session fills only its supported ranks and
// then sweeps the fixed order, avoiding repeated endpoint sorting.
type midpointGeometry struct {
	values []float64
	ranks  [][4]int
	pool   sync.Pool
}

func newMidpointGeometry(grid []Cell, step float64) *midpointGeometry {
	type point struct {
		value      float64
		cell, slot int
	}
	half := step / 2
	shift := half / math.Sqrt(3)
	factors := [2]float64{math.Exp(-shift), math.Exp(shift)}
	points := make([]point, 0, 4*len(grid))
	for i, c := range grid {
		for j, f := range factors {
			b := c.B * f
			points = append(points, point{(c.A - half) / b, i, 2 * j}, point{(c.A + half) / b, i, 2*j + 1})
		}
	}
	slices.SortFunc(points, func(a, b point) int { return cmp.Compare(a.value, b.value) })
	g := &midpointGeometry{values: make([]float64, len(points)), ranks: make([][4]int, len(grid))}
	for i, p := range points {
		g.values[i] = p.value
		g.ranks[p.cell][p.slot] = i
	}
	g.pool.New = func() any { return make([]float64, len(g.values)) }
	return g
}
func (g *midpointGeometry) quantiles(cells []Cell, indices []int, total float64) (result [3]float64) {
	density := g.pool.Get().([]float64)
	defer func() { clear(density); g.pool.Put(density) }()
	for i, c := range cells {
		ranks := g.ranks[indices[i]]
		weight := c.Weight / (2 * total)
		for j := 0; j < 4; j += 2 {
			lo, hi := ranks[j], ranks[j+1]
			d := weight / (g.values[hi] - g.values[lo])
			density[lo] += d
			density[hi] -= d
		}
	}
	levels := [3]float64{.05, .5, .95}
	last, mass, slope := g.values[0], 0., 0.
	next := 0
	for i, d := range density {
		if d == 0 {
			continue
		}
		at := g.values[i]
		increase := math.Max(0, slope) * (at - last)
		for next < 3 && slope > 0 && mass+increase >= levels[next] {
			result[next] = 3600 * math.Exp(math.Min(700, last+(levels[next]-mass)/slope))
			next++
		}
		if next == 3 {
			return result
		}
		mass += increase
		slope += d
		last = at
	}
	for next < 3 {
		result[next] = 3600 * math.Exp(math.Min(700, last))
		next++
	}
	return result
}

func (p Posterior) Predict(seconds float64) Estimate { return p.predict(seconds, nil) }

// PredictWithMidpoint reuses the gap-independent lifetime quantiles.
func (p Posterior) PredictWithMidpoint(seconds float64, midpoint [3]float64) Estimate {
	return p.predict(seconds, &midpoint)
}
func (p Posterior) predict(seconds float64, midpoint *[3]float64) Estimate {
	r := Estimate{OutsideRange: p.Samples == 0 || seconds < p.MinSeconds || seconds > p.MaxSeconds}
	zValues := make([]interval, 0, 2*len(p.Cells))
	var midpoints []interval
	useGeometry := midpoint == nil && p.sparse && p.geometry != nil && len(p.indices) == len(p.Cells)
	if midpoint == nil && !useGeometry {
		midpoints = make([]interval, 0, 2*len(p.Cells))
	}
	half := p.Step / 2
	shift := half / math.Sqrt(3)
	factors := [2]float64{math.Exp(-shift), math.Exp(shift)}
	xx := x(seconds)
	threshold := 0.
	if !p.sparse {
		threshold = p.supportThreshold()
	}
	total := 0.
	for _, c := range p.Cells {
		if c.Weight >= threshold {
			total += c.Weight
		}
	}
	for _, c := range p.Cells {
		if c.Weight < threshold {
			continue
		}
		for _, factor := range factors {
			b := c.B * factor
			w := c.Weight / (2 * total)
			z := c.A - b*xx
			r.P += w * (logistic(z-shift) + logistic(z+shift)) / 2
			zValues = append(zValues, interval{z - half, z + half, w})
			if midpoint == nil && !useGeometry {
				midpoints = append(midpoints, interval{(c.A - half) / b, (c.A + half) / b, w})
			}
		}
	}
	r.P = math.Min(1, r.P)
	r.Q = math.Max(0, math.Min(1, 1-mixtureCDF(zValues, 0)))
	r.Confidence = math.Max(r.Q, 1-r.Q)
	lo, hi := uniformQuantiles(zValues)
	r.Lower, r.Upper = logistic(lo), logistic(hi)
	if midpoint != nil {
		r.MidpointSeconds = *midpoint
	} else if useGeometry {
		r.MidpointSeconds = p.geometry.quantiles(p.Cells, p.indices, total)
	} else {
		for i, q := range mixtureQuantiles(midpoints, .05, .5, .95) {
			r.MidpointSeconds[i] = 3600 * math.Exp(math.Min(700, q))
		}
	}
	return r
}

// Snapshot shares immutable session contributions and copies mutable totals.
func (e *Engine) Snapshot() *Engine {
	result := *e
	result.groups = make(map[group]batch, len(e.groups))
	for k, v := range e.groups {
		result.groups[k] = v
	}
	result.paths = make(map[Path][]float64, len(e.paths))
	for k, v := range e.paths {
		result.paths[k] = append([]float64(nil), v...)
	}
	return &result
}

// RetainSupport leaves at most 1e-8 posterior mass outside the shared grid.
func (p Posterior) supportThreshold() float64 {
	threshold := 1e-9
	for {
		discarded := 0.
		for _, c := range p.Cells {
			if c.Weight < threshold {
				discarded += c.Weight
			}
		}
		if discarded <= 1e-8 {
			break
		}
		threshold /= 10
	}
	return threshold
}
func (p Posterior) RetainSupport(retained map[int]bool) {
	threshold := p.supportThreshold()
	for i, c := range p.Cells {
		if c.Weight >= threshold {
			retained[i] = true
		}
	}
}

// Pack encodes the union of the model and personalized posterior supports.
// Log weights use third-order differences within each contiguous grid row,
// then gzip and base64. The fixed-point log error is at most 5e-8.
func (p Posterior) Pack(retained map[int]bool) Posterior {
	if retained == nil {
		retained = map[int]bool{}
	}
	p.RetainSupport(retained)
	data := make([]byte, 0, len(p.Cells)*4)
	previousIndex, prior1, prior2, prior3, run := 0, int64(0), int64(0), int64(0), 0
	nB := int(math.Round(11/p.Step)) + 1
	for i, c := range p.Cells {
		if !retained[i] {
			continue
		}
		logWeight := int64(math.Round(c.LogWeight * 1e7))
		gap := i - previousIndex
		if gap != 1 || i%nB == 0 {
			run = 0
		}
		predicted := int64(0)
		switch run {
		case 0:
		case 1:
			predicted = prior1
		case 2:
			predicted = 2*prior1 - prior2
		default:
			predicted = 3*prior1 - 3*prior2 + prior3
		}
		data = binary.AppendUvarint(data, uint64(gap))
		data = binary.AppendVarint(data, logWeight-predicted)
		previousIndex, prior1, prior2, prior3 = i, logWeight, prior1, prior2
		run++
	}
	var compressed bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&compressed, gzip.DefaultCompression)
	_, _ = writer.Write(data)
	_ = writer.Close()
	p.GridWeights = base64.StdEncoding.EncodeToString(compressed.Bytes())
	return p
}

// MeanAndQ uses the same cell integration as Predict without constructing
// quantile intervals for chronological scoring.
func (p Posterior) MeanAndQ(seconds float64) (mean, q float64) {
	half := p.Step / 2
	xx := x(seconds)
	for _, c := range p.Cells {
		if c.Weight == 0 {
			continue
		}
		for _, offset := range []float64{-half / math.Sqrt(3), half / math.Sqrt(3)} {
			z := c.A - c.B*math.Exp(offset)*xx
			w := c.Weight / 2
			mean += w * (logistic(z-half/math.Sqrt(3)) + logistic(z+half/math.Sqrt(3))) / 2
			q += w * math.Max(0, math.Min(1, (z+half)/(2*half)))
		}
	}
	return math.Min(1, mean), math.Min(1, q)
}

// SparseForecast keeps the exact support used by Predict. The full base is
// untouched, so personalization can recover cells outside its model support.
func (e *Engine) SparseForecast(base Posterior, path Path, session string, now time.Time) (Posterior, []int) {
	local := e.groups[group{session, path}].likelihood
	if session == "" || len(local) == 0 {
		return base.sparseForecast()
	}
	scale := 1 / e.decay(now)
	maxLog := math.Inf(-1)
	for i, v := range base.logWeights {
		maxLog = math.Max(maxLog, v+scale*local[i])
	}
	type candidate struct {
		index  int
		weight float64
	}
	weights := make([]candidate, 0, len(base.Cells)/4)
	sum := 0.
	for i, v := range base.logWeights {
		logRelative := v + scale*local[i] - maxLog
		// Bound omitted relative mass by len(grid)*exp(-40), below 1e-12.
		if logRelative < -40 {
			continue
		}
		w := math.Exp(logRelative)
		weights = append(weights, candidate{i, w})
		sum += w
	}
	// Match supportThreshold in normalized coordinates.
	threshold := 1e-9
	for {
		discarded := 0.
		cut := threshold * sum
		for _, c := range weights {
			if c.weight < cut {
				discarded += c.weight
			}
		}
		if discarded <= 1e-8*sum {
			break
		}
		threshold /= 10
	}
	result := base
	result.Cells = make([]Cell, 0, len(base.Cells)/8)
	result.logWeights = nil
	result.sparse = true
	indices := make([]int, 0, len(base.Cells)/8)
	for _, item := range weights {
		if item.weight >= threshold*sum {
			c := base.Cells[item.index]
			c.Weight = item.weight / sum
			result.Cells = append(result.Cells, c)
			indices = append(indices, item.index)
		}
	}
	result.indices = indices
	return result, indices
}
func (p Posterior) sparseForecast() (Posterior, []int) {
	threshold := p.supportThreshold()
	cells := make([]Cell, 0, len(p.Cells)/8)
	indices := make([]int, 0, len(p.Cells)/8)
	for i, c := range p.Cells {
		if c.Weight >= threshold {
			cells = append(cells, c)
			indices = append(indices, i)
		}
	}
	p.Cells, p.logWeights = cells, nil
	p.sparse = true
	p.indices = indices
	return p, indices
}
