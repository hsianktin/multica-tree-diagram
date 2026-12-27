package daemon

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Run classes and admission (E1).
//
// A test run is confined to one CPU, and the daemon records the resources
// its process tree uses. A production run must name a
// successful test run of the same workload plus the scale it runs at; the
// daemon predicts its peak RAM, cores, disk and wall time from the test
// profile and admits it against the host's current workload. RAM is the
// binding resource on these hosts, so the memory check carries a safety
// margin and counts what running jobs are still predicted to grow into.

const (
	offloadClassTest       = "test"
	offloadClassProduction = "production"

	admissionAdmitted = "admitted"
	admissionWaiting  = "waiting"
	admissionRejected = "rejected"

	maxTestWallLimit = 6 * time.Hour

	offloadMaxSamples = 240
)

// offloadSample is one observation of the job's process tree. Done and Rate
// carry the job-reported progress at the same instant so a slowdown can be
// read against RSS growth or I/O.
type offloadSample struct {
	At          time.Time `json:"t"`
	Processes   int       `json:"processes"`
	CPUSeconds  float64   `json:"cpu_seconds"`
	CPUUtil     float64   `json:"cpu_util"`
	RSSBytes    int64     `json:"rss_bytes"`
	ReadBytes   int64     `json:"read_bytes"`
	WriteBytes  int64     `json:"write_bytes"`
	ReadRate    float64   `json:"read_bytes_per_s"`
	WriteRate   float64   `json:"write_bytes_per_s"`
	OutputBytes int64     `json:"output_bytes"`
	Done        *float64  `json:"done,omitempty"`
	Rate        *float64  `json:"rate,omitempty"`
}

// offloadProfile is the measured resource profile of one run.
type offloadProfile struct {
	PinnedCPU     *int            `json:"pinned_cpu,omitempty"`
	AffinityFixes int             `json:"affinity_fixes,omitempty"`
	Samples       []offloadSample `json:"samples,omitempty"`
	PeakRSSBytes  int64           `json:"peak_rss_bytes"`
	CPUSeconds    float64         `json:"cpu_seconds"`
	PeakCPUUtil   float64         `json:"peak_cpu_util"`
	AvgCPUUtil    float64         `json:"avg_cpu_util"`
	ReadBytes     int64           `json:"read_bytes"`
	WriteBytes    int64           `json:"write_bytes"`
	PeakReadRate  float64         `json:"peak_read_bytes_per_s"`
	PeakWriteRate float64         `json:"peak_write_bytes_per_s"`
	OutputBytes   int64           `json:"output_bytes"`
	WallSeconds   float64         `json:"wall_seconds"`
	PeakProcesses int             `json:"peak_processes"`
}

// addSample folds one observation into the profile. Rates are derived from the
// previous sample; the series is bounded by halving its interior.
func (p *offloadProfile) addSample(s offloadSample, startedAt time.Time) {
	if n := len(p.Samples); n > 0 {
		prev := p.Samples[n-1]
		if dt := s.At.Sub(prev.At).Seconds(); dt > 0 {
			s.CPUUtil = math.Max(0, (s.CPUSeconds-prev.CPUSeconds)/dt)
			s.ReadRate = math.Max(0, float64(s.ReadBytes-prev.ReadBytes)/dt)
			s.WriteRate = math.Max(0, float64(s.WriteBytes-prev.WriteBytes)/dt)
		}
	} else if dt := s.At.Sub(startedAt).Seconds(); dt > 0 {
		s.CPUUtil = s.CPUSeconds / dt
	}
	p.Samples = append(p.Samples, s)
	if len(p.Samples) > offloadMaxSamples {
		kept := make([]offloadSample, 0, offloadMaxSamples/2+32)
		head := p.Samples[:len(p.Samples)-32]
		for i, x := range head {
			if i%2 == 0 {
				kept = append(kept, x)
			}
		}
		p.Samples = append(kept, p.Samples[len(p.Samples)-32:]...)
	}
	p.PeakRSSBytes = max(p.PeakRSSBytes, s.RSSBytes)
	p.PeakProcesses = max(p.PeakProcesses, s.Processes)
	// Counters are cumulative over live processes; a child that exits takes
	// its counters with it, so keep the maximum seen.
	p.CPUSeconds = math.Max(p.CPUSeconds, s.CPUSeconds)
	p.ReadBytes = max(p.ReadBytes, s.ReadBytes)
	p.WriteBytes = max(p.WriteBytes, s.WriteBytes)
	p.OutputBytes = max(p.OutputBytes, s.OutputBytes)
	p.PeakCPUUtil = math.Max(p.PeakCPUUtil, s.CPUUtil)
	p.PeakReadRate = math.Max(p.PeakReadRate, s.ReadRate)
	p.PeakWriteRate = math.Max(p.PeakWriteRate, s.WriteRate)
	p.WallSeconds = math.Max(0, s.At.Sub(startedAt).Seconds())
	if p.WallSeconds > 0 {
		p.AvgCPUUtil = p.CPUSeconds / p.WallSeconds
	}
}

// offloadScale states how a production run relates to its test run.
type offloadScale struct {
	// Cores the production run may use (each replica is assumed to use what
	// the single-core test used).
	Cores int `json:"cores"`
	// SizeFactor is the problem size relative to the test (2 = twice the
	// size per replica).
	SizeFactor float64 `json:"size_factor"`
	// Replicas is the number of independent copies of the test workload the
	// production run executes concurrently.
	Replicas int `json:"replicas"`
	// MemScaling is how one replica's memory grows with SizeFactor:
	// constant | linear.
	MemScaling string `json:"mem_scaling"`
	// TimeScaling is how one replica's CPU time grows with SizeFactor:
	// constant | linear | nlogn | quadratic.
	TimeScaling string `json:"time_scaling"`
	Note        string `json:"note,omitempty"`
}

func normalizeScale(s offloadScale) (offloadScale, error) {
	if s.Replicas <= 0 {
		s.Replicas = 1
	}
	if s.Cores <= 0 {
		s.Cores = s.Replicas
	}
	if s.SizeFactor == 0 {
		s.SizeFactor = 1
	}
	if s.SizeFactor < 0 || math.IsNaN(s.SizeFactor) || math.IsInf(s.SizeFactor, 0) {
		return s, errors.New("scale size_factor must be positive")
	}
	if s.MemScaling == "" {
		s.MemScaling = "linear"
	}
	if s.TimeScaling == "" {
		s.TimeScaling = "linear"
	}
	switch s.MemScaling {
	case "constant", "linear":
	default:
		return s, fmt.Errorf("unknown mem_scaling %q (constant|linear)", s.MemScaling)
	}
	switch s.TimeScaling {
	case "constant", "linear", "nlogn", "quadratic":
	default:
		return s, fmt.Errorf("unknown time_scaling %q (constant|linear|nlogn|quadratic)", s.TimeScaling)
	}
	return s, nil
}

func timeFactor(scaling string, f float64) float64 {
	switch scaling {
	case "constant":
		return 1
	case "nlogn":
		// n log n relative to the test size; guard log(1)=0 for f near 1.
		if f <= 1 {
			return f
		}
		return f * (1 + math.Log2(f)/10)
	case "quadratic":
		return f * f
	default:
		return f
	}
}

type offloadPrediction struct {
	FromTest     string       `json:"from_test"`
	Scale        offloadScale `json:"scale"`
	PeakRSSBytes int64        `json:"peak_rss_bytes"`
	Cores        int          `json:"cores"`
	DiskBytes    int64        `json:"disk_bytes"`
	CPUSeconds   float64      `json:"cpu_seconds"`
	WallSeconds  float64      `json:"wall_seconds"`
	MemMargin    float64      `json:"mem_margin"`
	Basis        string       `json:"basis"`
}

// predictProduction scales a test profile to a production run.
func predictProduction(testID string, test offloadProfile, scale offloadScale) offloadPrediction {
	const memMargin = 0.25
	f := scale.SizeFactor
	r := float64(scale.Replicas)
	memPer := float64(test.PeakRSSBytes)
	if scale.MemScaling == "linear" {
		memPer *= f
	}
	cpuPer := test.CPUSeconds * timeFactor(scale.TimeScaling, f)
	wallPer := test.WallSeconds * timeFactor(scale.TimeScaling, f)
	// Replicas beyond the core budget run in waves.
	waves := math.Ceil(r / float64(max(1, scale.Cores)))
	disk := float64(max(test.WriteBytes, test.OutputBytes)) * r
	if scale.MemScaling == "linear" {
		disk *= f
	}
	return offloadPrediction{
		FromTest:     testID,
		Scale:        scale,
		PeakRSSBytes: int64(math.Ceil(memPer * math.Min(r, float64(max(1, scale.Cores))) * (1 + memMargin))),
		Cores:        scale.Cores,
		DiskBytes:    int64(math.Ceil(disk)),
		CPUSeconds:   cpuPer * r,
		WallSeconds:  wallPer * waves,
		MemMargin:    memMargin,
		Basis: fmt.Sprintf("test %s: peak RSS %s, %.0f CPU-s, %.0f s wall; ×%d replicas on %d cores, size ×%g (mem %s, time %s), +%.0f%% memory margin",
			shortID(testID), formatIEC(test.PeakRSSBytes), test.CPUSeconds, test.WallSeconds, scale.Replicas, scale.Cores, f, scale.MemScaling, scale.TimeScaling, memMargin*100),
	}
}

// hostSnapshot is the host's current capacity and load.
type hostSnapshot struct {
	Hostname     string    `json:"hostname"`
	CPUs         int       `json:"cpus"`
	MemTotal     int64     `json:"mem_total_bytes"`
	MemAvailable int64     `json:"mem_available_bytes"`
	Load1        float64   `json:"load1"`
	DiskTotal    int64     `json:"disk_total_bytes"`
	DiskFree     int64     `json:"disk_free_bytes"`
	At           time.Time `json:"at"`
}

// runningReservation is what one admitted, still-running job holds.
type runningReservation struct {
	PredictedPeak int64
	ObservedRSS   int64
	Cores         int
}

type admissionPolicy struct {
	MemSafetyFraction float64
	MemSafetyMinBytes int64
	DiskSafetyBytes   int64
}

func defaultAdmissionPolicy() admissionPolicy {
	return admissionPolicy{MemSafetyFraction: 0.10, MemSafetyMinBytes: 2 << 30, DiskSafetyBytes: 5 << 30}
}

type offloadAdmission struct {
	Decision      string       `json:"decision"`
	Reason        string       `json:"reason"`
	DecidedAt     time.Time    `json:"decided_at"`
	Evaluations   int          `json:"evaluations"`
	Host          hostSnapshot `json:"host"`
	MemHeadroom   int64        `json:"mem_headroom_bytes"`
	CoresFree     int          `json:"cores_free"`
	ReservedBytes int64        `json:"reserved_bytes"`
}

// admitProduction decides whether a predicted run fits the host now (admitted),
// may fit once running jobs finish (waiting), or can never fit (rejected).
//
// Memory headroom = MemAvailable − Σ running jobs' remaining predicted growth
// (predicted peak − observed RSS) − safety. MemAvailable already reflects
// everything else on the host, including the running jobs' current RSS.
func admitProduction(pred offloadPrediction, host hostSnapshot, running []runningReservation, pol admissionPolicy) offloadAdmission {
	safety := max(int64(pol.MemSafetyFraction*float64(host.MemTotal)), pol.MemSafetyMinBytes)
	var growth int64
	coresUsed := 0
	for _, r := range running {
		growth += max(0, r.PredictedPeak-r.ObservedRSS)
		coresUsed += max(1, r.Cores)
	}
	a := offloadAdmission{Host: host, ReservedBytes: growth, MemHeadroom: host.MemAvailable - growth - safety, CoresFree: host.CPUs - coresUsed}
	switch {
	case host.MemTotal > 0 && pred.PeakRSSBytes > host.MemTotal-safety:
		a.Decision = admissionRejected
		a.Reason = fmt.Sprintf("predicted peak RAM %s exceeds this host's usable RAM %s (total %s − safety %s)", formatIEC(pred.PeakRSSBytes), formatIEC(host.MemTotal-safety), formatIEC(host.MemTotal), formatIEC(safety))
	case host.CPUs > 0 && pred.Cores > host.CPUs:
		a.Decision = admissionRejected
		a.Reason = fmt.Sprintf("requested %d cores but this host has %d", pred.Cores, host.CPUs)
	case host.DiskTotal > 0 && pred.DiskBytes > host.DiskTotal-pol.DiskSafetyBytes:
		a.Decision = admissionRejected
		a.Reason = fmt.Sprintf("predicted disk %s exceeds the artifact filesystem (%s)", formatIEC(pred.DiskBytes), formatIEC(host.DiskTotal))
	case pred.PeakRSSBytes > a.MemHeadroom:
		a.Decision = admissionWaiting
		a.Reason = fmt.Sprintf("needs %s RAM; headroom now %s (available %s − running jobs' predicted growth %s − safety %s)", formatIEC(pred.PeakRSSBytes), formatIEC(max(0, a.MemHeadroom)), formatIEC(host.MemAvailable), formatIEC(growth), formatIEC(safety))
	case pred.Cores > a.CoresFree:
		a.Decision = admissionWaiting
		a.Reason = fmt.Sprintf("needs %d cores; %d free after running compute jobs", pred.Cores, max(0, a.CoresFree))
	case host.DiskTotal > 0 && pred.DiskBytes > host.DiskFree-pol.DiskSafetyBytes:
		a.Decision = admissionWaiting
		a.Reason = fmt.Sprintf("needs %s disk; %s free", formatIEC(pred.DiskBytes), formatIEC(host.DiskFree))
	default:
		a.Decision = admissionAdmitted
		a.Reason = fmt.Sprintf("fits: %s RAM within %s headroom, %d of %d free cores", formatIEC(pred.PeakRSSBytes), formatIEC(a.MemHeadroom), pred.Cores, a.CoresFree)
	}
	return a
}

// offloadActual compares a finished production run with its prediction.
type offloadActual struct {
	PeakRSSBytes int64   `json:"peak_rss_bytes"`
	WallSeconds  float64 `json:"wall_seconds"`
	CPUSeconds   float64 `json:"cpu_seconds"`
	DiskBytes    int64   `json:"disk_bytes"`
	RSSRatio     float64 `json:"rss_ratio,omitempty"`
	WallRatio    float64 `json:"wall_ratio,omitempty"`
}

func compareActual(p offloadProfile, pred *offloadPrediction) offloadActual {
	a := offloadActual{PeakRSSBytes: p.PeakRSSBytes, WallSeconds: p.WallSeconds, CPUSeconds: p.CPUSeconds, DiskBytes: max(p.WriteBytes, p.OutputBytes)}
	if pred != nil {
		if pred.PeakRSSBytes > 0 {
			a.RSSRatio = float64(a.PeakRSSBytes) / float64(pred.PeakRSSBytes)
		}
		if pred.WallSeconds > 0 {
			a.WallRatio = a.WallSeconds / pred.WallSeconds
		}
	}
	return a
}

func formatIEC(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}
