//go:build linux

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
)

// The test binary doubles as a measurable workload: with
// MULTICA_OFFLOAD_HELPER set it allocates and touches memory, burns CPU,
// writes a file and reports progress, then exits.
func TestMain(m *testing.M) {
	processtree.MaybeRunComputeHelper()
	if mode := os.Getenv("MULTICA_OFFLOAD_HELPER"); mode != "" {
		os.Exit(offloadHelper(mode))
	}
	os.Exit(m.Run())
}

func offloadHelper(mode string) int {
	progress := os.Getenv("MULTICA_COMPUTE_PROGRESS")
	report := func(done, total float64) {
		if progress == "" {
			return
		}
		f, err := os.OpenFile(progress, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		fmt.Fprintf(f, "{\"done\": %g, \"total\": %g, \"unit\": \"steps\"}\n", done, total)
		f.Close()
	}
	switch mode {
	case "profile":
		// ~64 MiB resident, ~0.6 s of CPU, 8 MiB written.
		buf := make([]byte, 64<<20)
		for i := range buf {
			buf[i] = byte(i)
		}
		report(1, 4)
		deadline := time.Now().Add(600 * time.Millisecond)
		x := 0
		for time.Now().Before(deadline) {
			x++
		}
		report(2, 4)
		if err := os.WriteFile("written.bin", buf[:8<<20], 0o600); err != nil {
			return 3
		}
		report(4, 4)
		time.Sleep(300 * time.Millisecond)
		_ = buf[len(buf)-1] + byte(x)
		return 0
	case "stall":
		report(1, 100)
		time.Sleep(200 * time.Millisecond)
		report(2, 100)
		time.Sleep(1500 * time.Millisecond)
		return 0
	}
	return 2
}

func helperCommand(mode string) ([]string, map[string]string) {
	return []string{os.Args[0], "-test.run=^$"}, map[string]string{"MULTICA_OFFLOAD_HELPER": mode}
}

type fakeProbe struct {
	mu   sync.Mutex
	snap hostSnapshot
}

func (f *fakeProbe) set(s hostSnapshot) { f.mu.Lock(); f.snap = s; f.mu.Unlock() }
func (f *fakeProbe) snapshot(string) (hostSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}

const gib = int64(1) << 30

func roomyHost() hostSnapshot {
	return hostSnapshot{Hostname: "fixture", CPUs: 16, MemTotal: 64 * gib, MemAvailable: 48 * gib, DiskTotal: 1000 * gib, DiskFree: 500 * gib}
}

func newClassTestManager(t *testing.T, recorder *callbackRecorder, probe hostProbe) (*offloadManager, string) {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
	m.sampleTick = 100 * time.Millisecond
	if probe != nil {
		m.probe = probe
	}
	if err := m.start(ctx); err != nil {
		t.Fatal(err)
	}
	return m, root
}

func classOwner(root string) offloadOwner {
	return offloadOwner{IssueID: "issue-e1", AgentID: "agent-e1", AgentName: "pi-research", TaskID: "task-e1", WorkspaceID: "ws-e1", WorkDir: root}
}

// seedTest inserts a succeeded, measured test run without executing one.
func seedTest(t *testing.T, m *offloadManager, root, workload string, profile offloadProfile) string {
	t.Helper()
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", time.Now().UnixNano()%1e12)
	now := time.Now().UTC()
	job := &offloadJob{Version: offloadStateVersion, ID: id, OwnerIssueID: "issue-e1", OwnerAgentID: "agent-e1", OwnerWorkspaceID: "ws-e1", Workload: workload, Command: []string{"true"}, WorkDir: root, ArtifactRoot: root, Status: "succeeded", CreatedAt: now, CompletedAt: &now, Class: offloadClassTest, Profile: &profile, ManifestPath: filepath.Join(root, ".multica", "offloads", id+".json"), Callback: offloadCallbackState{DeliveredAt: &now}}
	if err := m.persist(job); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.jobs[id] = job
	m.mu.Unlock()
	return id
}

func TestOffloadTestRunIsPinnedToOneCPU(t *testing.T) {
	before := processAffinity(0)
	recorder := &callbackRecorder{}
	m, root := newClassTestManager(t, recorder, nil)
	script := `grep Cpus_allowed_list /proc/self/status > parent.txt; sh -c 'grep Cpus_allowed_list /proc/self/status' > child.txt; sleep 0.3`
	job, err := m.submit(classOwner(root), offloadSubmission{Workload: "pin", Command: []string{"sh", "-c", script}, WorkDir: root, Class: "test"})
	if err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Status == "succeeded" })
	if done.Profile == nil || done.Profile.PinnedCPU == nil {
		t.Fatalf("profile = %+v, want a pinned CPU", done.Profile)
	}
	want := strconv.Itoa(*done.Profile.PinnedCPU)
	for _, name := range []string{"parent.txt", "child.txt"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "Cpus_allowed_list:"))
		if got != want {
			t.Fatalf("%s: Cpus_allowed_list=%q, want only CPU %s", name, got, want)
		}
	}
	// The daemon's own threads must not inherit the pin.
	if after := processAffinity(0); len(after) != len(before) {
		t.Fatalf("daemon thread affinity changed from %v to %v", before, after)
	}
}

func TestEnforceAffinityRepinsEscapedProcess(t *testing.T) {
	if len(processAffinity(0)) < 2 {
		t.Skip("needs at least two CPUs")
	}
	cmd := exec.Command("sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	cpu := processAffinity(0)[0]
	if fixed := enforceAffinity([]int{cmd.Process.Pid}, cpu); fixed != 1 {
		t.Fatalf("fixed = %d, want 1", fixed)
	}
	if got := processAffinity(cmd.Process.Pid); len(got) != 1 || got[0] != cpu {
		t.Fatalf("affinity after enforce = %v, want [%d]", got, cpu)
	}
	if fixed := enforceAffinity([]int{cmd.Process.Pid}, cpu); fixed != 0 {
		t.Fatalf("second enforce fixed %d, want 0", fixed)
	}
}

func TestOffloadTestRunCapturesProfile(t *testing.T) {
	recorder := &callbackRecorder{}
	m, root := newClassTestManager(t, recorder, nil)
	command, env := helperCommand("profile")
	job, err := m.submit(classOwner(root), offloadSubmission{Workload: "profile", Command: command, Environment: env, WorkDir: root, Outputs: []string{"written.bin"}, Class: "test"})
	if err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
	p := done.Profile
	if p == nil {
		t.Fatal("no profile")
	}
	t.Logf("profile: peakRSS=%s cpu=%.2fs wall=%.2fs write=%s output=%s samples=%d", formatIEC(p.PeakRSSBytes), p.CPUSeconds, p.WallSeconds, formatIEC(p.WriteBytes), formatIEC(p.OutputBytes), len(p.Samples))
	if p.PeakRSSBytes < 60<<20 {
		t.Fatalf("peak RSS %s, want ≥ 60 MiB", formatIEC(p.PeakRSSBytes))
	}
	if p.CPUSeconds < 0.4 || p.WallSeconds < 0.8 {
		t.Fatalf("cpu=%.2f wall=%.2f", p.CPUSeconds, p.WallSeconds)
	}
	if p.OutputBytes < 8<<20 {
		t.Fatalf("output bytes %d, want ≥ 8 MiB", p.OutputBytes)
	}
	if len(p.Samples) < 3 {
		t.Fatalf("samples = %d, want a time series", len(p.Samples))
	}
	if p.PeakCPUUtil > 1.5 {
		t.Fatalf("peak CPU utilisation %.2f exceeds one core", p.PeakCPUUtil)
	}
	if done.ProgressReport == nil || done.ProgressReport.Done != 4 || done.ProgressReport.Total != 4 {
		t.Fatalf("progress report = %+v", done.ProgressReport)
	}
	withDone := 0
	for _, s := range p.Samples {
		if s.Done != nil {
			withDone++
		}
	}
	if withDone == 0 {
		t.Fatal("no resource sample carries the progress value next to it")
	}
	if !strings.Contains(recorder.body, "Measured:") || !strings.Contains(recorder.body, "--from-test "+job.ID) {
		t.Fatalf("callback body = %q", recorder.body)
	}
}

func TestOffloadProductionRequiresSuccessfulTestRun(t *testing.T) {
	recorder := &callbackRecorder{}
	probe := &fakeProbe{snap: roomyHost()}
	m, root := newClassTestManager(t, recorder, probe)
	scale := &offloadScale{Cores: 2, Replicas: 2}
	cases := []struct {
		name string
		sub  offloadSubmission
		want string
	}{
		{"no test", offloadSubmission{Class: "production", Scale: scale}, "requires --from-test"},
		{"unknown test", offloadSubmission{Class: "production", FromTest: "nope", Scale: scale}, "not known to this daemon"},
		{"no scale", offloadSubmission{Class: "production", FromTest: "nope"}, "requires its scale"},
		{"bad class", offloadSubmission{Class: "bulk"}, "unknown class"},
	}
	for _, tc := range cases {
		tc.sub.Command, tc.sub.WorkDir = []string{"true"}, root
		if _, err := m.submit(classOwner(root), tc.sub); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	failed := seedTest(t, m, root, "sim", offloadProfile{PeakRSSBytes: gib})
	m.mu.Lock()
	m.jobs[failed].Status = "failed"
	m.mu.Unlock()
	if _, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: failed, Scale: scale, Command: []string{"true"}, WorkDir: root}); err == nil || !strings.Contains(err.Error(), "has not succeeded") {
		t.Fatalf("failed test admitted: %v", err)
	}
	ok := seedTest(t, m, root, "sim", offloadProfile{PeakRSSBytes: gib})
	if _, err := m.submit(classOwner(root), offloadSubmission{Class: "production", Workload: "other", FromTest: ok, Scale: scale, Command: []string{"true"}, WorkDir: root}); err == nil || !strings.Contains(err.Error(), "differs from test run workload") {
		t.Fatalf("different workload admitted: %v", err)
	}
}

func TestOffloadProductionRejectedWhenItCanNeverFit(t *testing.T) {
	recorder := &callbackRecorder{}
	probe := &fakeProbe{snap: hostSnapshot{CPUs: 6, MemTotal: 16 * gib, MemAvailable: 15 * gib}}
	m, root := newClassTestManager(t, recorder, probe)
	test := seedTest(t, m, root, "sim", offloadProfile{PeakRSSBytes: 4 * gib, CPUSeconds: 60, WallSeconds: 60})
	_, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: test, Scale: &offloadScale{Cores: 4, Replicas: 4}, Command: []string{"true"}, WorkDir: root})
	var rejected *offloadRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v, want rejection", err)
	}
	// 4 replicas × 4 GiB × 1.25 = 20 GiB > 16 GiB − 2 GiB safety.
	if rejected.Prediction.PeakRSSBytes != 20*gib || rejected.Admission.Decision != admissionRejected {
		t.Fatalf("prediction=%+v admission=%+v", rejected.Prediction, rejected.Admission)
	}
	if len(m.list()) != 1 {
		t.Fatalf("a rejected run must not be recorded as a job: %d jobs", len(m.list()))
	}
	if _, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: test, Scale: &offloadScale{Cores: 8, Replicas: 1}, Command: []string{"true"}, WorkDir: root}); !errors.As(err, &rejected) || !strings.Contains(err.Error(), "8 cores") {
		t.Fatalf("too many cores: %v", err)
	}
}

func TestOffloadProductionQueuesWhileHostIsBusyThenRecordsActual(t *testing.T) {
	recorder := &callbackRecorder{}
	busy := roomyHost()
	busy.MemAvailable = 3 * gib // other work holds the RAM right now
	probe := &fakeProbe{snap: busy}
	m, root := newClassTestManager(t, recorder, probe)
	test := seedTest(t, m, root, "sim", offloadProfile{PeakRSSBytes: 2 * gib, CPUSeconds: 1, WallSeconds: 1})
	job, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: test, Scale: &offloadScale{Cores: 2, Replicas: 2, Note: "two seeds"}, Command: []string{"sh", "-c", "sleep 0.2"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "queued" || job.Admission == nil || job.Admission.Decision != admissionWaiting || !strings.Contains(job.Admission.Reason, "headroom") {
		t.Fatalf("submitted = status %q admission %+v", job.Status, job.Admission)
	}
	if job.Prediction == nil || job.Prediction.PeakRSSBytes != 5*gib || job.Prediction.Cores != 2 {
		t.Fatalf("prediction = %+v, want 2×2 GiB×1.25 = 5 GiB on 2 cores", job.Prediction)
	}
	time.Sleep(300 * time.Millisecond)
	m.schedule()
	if j, _ := m.get(job.ID); j.Status != "queued" || j.Admission.Evaluations < 2 {
		t.Fatalf("busy host admitted the run: %+v", j.Admission)
	}
	probe.set(roomyHost())
	m.schedule()
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
	if done.Admission.Decision != admissionAdmitted {
		t.Fatalf("admission = %+v", done.Admission)
	}
	if done.Actual == nil || done.Actual.WallSeconds <= 0 || done.Actual.RSSRatio <= 0 || done.Actual.WallRatio <= 0 {
		t.Fatalf("actual = %+v", done.Actual)
	}
	if !strings.Contains(recorder.body, "Predicted vs actual") {
		t.Fatalf("callback = %q", recorder.body)
	}
	if _, err := os.Stat(done.ManifestPath); err != nil {
		t.Fatalf("manifest: %v", err)
	}
}

func TestOffloadWaitingProductionRunsAreFIFO(t *testing.T) {
	recorder := &callbackRecorder{}
	busy := roomyHost()
	busy.MemAvailable = 8 * gib
	probe := &fakeProbe{snap: busy}
	m, root := newClassTestManager(t, recorder, probe)
	big := seedTest(t, m, root, "big", offloadProfile{PeakRSSBytes: 8 * gib, WallSeconds: 1})
	small := seedTest(t, m, root, "small", offloadProfile{PeakRSSBytes: 100 << 20, WallSeconds: 1})
	first, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: big, Scale: &offloadScale{Cores: 1}, Command: []string{"true"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.submit(classOwner(root), offloadSubmission{Class: "production", FromTest: small, Scale: &offloadScale{Cores: 1}, Command: []string{"true"}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	for _, id := range []string{first.ID, second.ID} {
		if j, _ := m.get(id); j.Status != "queued" {
			t.Fatalf("job %s status %q; the small run must wait behind the earlier big one", id, j.Status)
		}
	}
	if _, err := m.requestCancel(first.ID); err != nil {
		t.Fatal(err)
	}
	waitOffload(t, m, first.ID, func(j *offloadJob) bool { return j.Status == "cancelled" && j.Callback.DeliveredAt != nil })
	m.schedule()
	waitOffload(t, m, second.ID, func(j *offloadJob) bool { return j.Status == "succeeded" && j.Callback.DeliveredAt != nil })
}

func TestOffloadProductionRunsSeriallyWithSeparateCallbacks(t *testing.T) {
	recorder := &callbackRecorder{}
	m, root := newClassTestManager(t, recorder, &fakeProbe{snap: roomyHost()})
	pilot := seedTest(t, m, root, "fifo", offloadProfile{PeakRSSBytes: 100 << 20, WallSeconds: 1})

	submit := func(issue, task, class string, command []string) *offloadJob {
		t.Helper()
		owner := classOwner(root)
		owner.IssueID, owner.TaskID = issue, task
		in := offloadSubmission{Class: class, Command: command, WorkDir: root, Callback: offloadCallbackPolicy{WakeAgent: true}}
		if class == offloadClassProduction {
			in.FromTest, in.Scale = pilot, &offloadScale{Cores: 1}
		}
		job, err := m.submit(owner, in)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	gate := func(name string) []string {
		return []string{"sh", "-c", `until test -f "$1"; do sleep 0.02; done`, "gate", name}
	}
	release := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pending := func(job *offloadJob) {
		t.Helper()
		got, _ := m.get(job.ID)
		if got.Status != "queued" || got.StartedAt != nil {
			t.Fatalf("%s started out of turn: %s", got.OwnerIssueID, got.Status)
		}
	}
	running := func(job *offloadJob) {
		t.Helper()
		waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Status == "running" })
	}
	finished := func(job *offloadJob) *offloadJob {
		t.Helper()
		return waitOffload(t, m, job.ID, func(j *offloadJob) bool {
			return j.Status == "succeeded" && j.Callback.DeliveredAt != nil
		})
	}

	earlyTest := submit("test-before", "task-before", offloadClassTest, gate("release-test"))
	running(earlyTest)
	first := submit("child-one", "task-one", offloadClassProduction, gate("release-first"))
	second := submit("child-two", "task-two", offloadClassProduction, gate("release-second"))
	lateTest := submit("test-after", "task-after", offloadClassTest, []string{"true"})
	pending(first)
	pending(second)
	pending(lateTest)
	release("release-test")
	running(first)
	pending(second)
	pending(lateTest)
	release("release-first")
	running(second)
	pending(lateTest)
	release("release-second")

	testDone, firstDone, secondDone, lateDone := finished(earlyTest), finished(first), finished(second), finished(lateTest)
	if firstDone.StartedAt.Before(*testDone.CompletedAt) ||
		secondDone.StartedAt.Before(*firstDone.CompletedAt) ||
		lateDone.StartedAt.Before(*secondDone.CompletedAt) {
		t.Fatal("test and production executions overlapped or production order changed")
	}
	want := map[string]string{"child-one": "task-one", "child-two": "task-two"}
	for _, delivery := range recorder.snapshot() {
		if task, ok := want[delivery.IssueID]; ok {
			if delivery.TaskID != task || !delivery.WakeAgent {
				t.Fatalf("wrong callback: %+v", delivery)
			}
			delete(want, delivery.IssueID)
		} else if delivery.IssueID == "child-one" || delivery.IssueID == "child-two" {
			t.Fatalf("duplicate callback to %s", delivery.IssueID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing callbacks to %v", want)
	}
}

func TestOffloadTestRunWallCap(t *testing.T) {
	for _, path := range []string{"local", "placed"} {
		for _, capped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/capped=%t", path, capped), func(t *testing.T) {
				root := t.TempDir()
				recorder := &callbackRecorder{}
				m := newOffloadManager(filepath.Join(root, "queue"), offloadTestLogger(), recorder.post)
				m.sharedRoot = filepath.Join(root, "shared")
				work := filepath.Join(m.sharedRoot, "work")
				if err := os.MkdirAll(work, 0o700); err != nil {
					t.Fatal(err)
				}
				start := time.Now().UTC()
				var elapsed atomic.Int64
				m.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
				m.sampleTick = 20 * time.Millisecond
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if err := m.start(ctx); err != nil {
					t.Fatal(err)
				}

				command := []string{"sleep", "30"}
				var job *offloadJob
				var err error
				if path == "placed" {
					body := map[string]any{"command": command, "workdir": work, "class": "test"}
					if capped {
						body["max_wall_seconds"] = 1
					}
					job, err = m.acceptPlacement(placementFixture(t, "66666666-6666-4666-8666-666666666666", body))
				} else {
					in := offloadSubmission{Command: command, WorkDir: work, Class: "test"}
					if capped {
						in.MaxWallSeconds = new(1)
					}
					job, err = m.submit(classOwner(root), in)
				}
				if err != nil {
					t.Fatal(err)
				}
				wantWallSecs := 0
				if capped {
					wantWallSecs = 1
				}
				if job.WallLimitSecs != wantWallSecs {
					t.Fatalf("wall limit = %d seconds, want %d", job.WallLimitSecs, wantWallSecs)
				}
				// Running status is assigned before staging or process launch.
				waitOffload(t, m, job.ID, func(j *offloadJob) bool {
					return j.Status == "running" && j.Profile != nil && len(j.Profile.Samples) > 0
				})
				wantStatus, wantExit := "failed", "wall_limit"
				if capped {
					elapsed.Store(int64(2 * time.Second))
				} else {
					// Cross the old default and wait for the supervisor to see it.
					elapsed.Store(int64(31 * time.Minute))
					alive := waitOffload(t, m, job.ID, func(j *offloadJob) bool {
						return terminalOffloadStatus(j.Status) || (j.HeartbeatAt != nil && j.HeartbeatAt.After(start))
					})
					if alive.Status != "running" || alive.WallLimited {
						t.Fatalf("uncapped job stopped: status=%s exit=%+v", alive.Status, alive.Exit)
					}
					if _, err := m.requestCancel(job.ID); err != nil {
						t.Fatal(err)
					}
					wantStatus, wantExit = "cancelled", "cancelled"
				}
				done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) && j.Callback.DeliveredAt != nil })
				if done.Status != wantStatus || done.Exit == nil || done.Exit.Class != wantExit || done.WallLimited != capped {
					t.Fatalf("status=%q exit=%+v wall_limited=%t, want %s/%s, wall_limited=%t", done.Status, done.Exit, done.WallLimited, wantStatus, wantExit, capped)
				}
			})
		}
	}
}

func TestOffloadRejectsInvalidWallCap(t *testing.T) {
	m, root := newClassTestManager(t, &callbackRecorder{}, nil)
	for _, seconds := range []int{-1, 0, int((7 * time.Hour).Seconds())} {
		if _, err := m.submit(classOwner(root), offloadSubmission{Command: []string{"true"}, WorkDir: root, MaxWallSeconds: &seconds}); err == nil {
			t.Fatalf("accepted explicit wall cap of %d seconds", seconds)
		}
	}
}

// A stalled job keeps its trend in the manifest but posts nothing on the issue
// besides the terminal callback (DEMO1-2566).
func TestOffloadStallPostsNoNotice(t *testing.T) {
	recorder := &callbackRecorder{}
	m, root := newClassTestManager(t, recorder, nil)
	m.progress = progressPolicy{ShortWindow: 200 * time.Millisecond, LongWindow: time.Second, EarlyWindow: 200 * time.Millisecond, SlowingDrop: 0.3, SlowingSustain: 10 * time.Second, StallFloor: 500 * time.Millisecond, StallFactor: 1}
	command, env := helperCommand("stall")
	job, err := m.submit(classOwner(root), offloadSubmission{Workload: "stall", Command: command, Environment: env, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	sawStall := false
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool {
		if j.ProgressReport != nil && j.ProgressReport.Trend == progressTrendStalled {
			sawStall = true
		}
		return j.Status == "succeeded" && j.Callback.DeliveredAt != nil
	})
	if !sawStall {
		t.Fatalf("trend never reached stalled; progress = %+v", done.ProgressReport)
	}
	if len(done.Notices) != 0 {
		t.Fatalf("notices = %+v, want none", done.Notices)
	}
	deliveries := recorder.snapshot()
	if len(deliveries) != 1 || strings.Contains(deliveries[0].Content, "Compute supervision") {
		t.Fatalf("deliveries = %+v, want only the terminal callback", deliveries)
	}
}

func TestAdmitProductionCountsRunningJobsGrowth(t *testing.T) {
	host := roomyHost() // 48 GiB available, safety max(6.4 GiB, 2 GiB)
	pred := offloadPrediction{PeakRSSBytes: 20 * gib, Cores: 4}
	if a := admitProduction(pred, host, nil, defaultAdmissionPolicy()); a.Decision != admissionAdmitted {
		t.Fatalf("idle host: %+v", a)
	}
	// A running job predicted to reach 40 GiB that is at 10 GiB now will
	// take 30 GiB more: 48 − 30 − 6.4 = 11.6 GiB headroom < 20 GiB.
	running := []runningReservation{{PredictedPeak: 40 * gib, ObservedRSS: 10 * gib, Cores: 4}}
	if a := admitProduction(pred, host, running, defaultAdmissionPolicy()); a.Decision != admissionWaiting || a.ReservedBytes != 30*gib {
		t.Fatalf("with growth reservation: %+v", a)
	}
	busyCores := []runningReservation{{Cores: 14}}
	if a := admitProduction(pred, host, busyCores, defaultAdmissionPolicy()); a.Decision != admissionWaiting || !strings.Contains(a.Reason, "cores") {
		t.Fatalf("cores: %+v", a)
	}
}

func TestPredictProductionScaling(t *testing.T) {
	test := offloadProfile{PeakRSSBytes: gib, CPUSeconds: 100, WallSeconds: 110, WriteBytes: gib}
	scale, err := normalizeScale(offloadScale{Cores: 4, Replicas: 8, SizeFactor: 2, MemScaling: "linear", TimeScaling: "quadratic"})
	if err != nil {
		t.Fatal(err)
	}
	p := predictProduction("t", test, scale)
	// 4 concurrent replicas × 2 GiB × 1.25
	if p.PeakRSSBytes != 10*gib {
		t.Fatalf("peak = %s", formatIEC(p.PeakRSSBytes))
	}
	// 2 waves × 110 s × 4
	if p.WallSeconds != 880 || p.CPUSeconds != 3200 {
		t.Fatalf("wall=%v cpu=%v", p.WallSeconds, p.CPUSeconds)
	}
	if p.DiskBytes != 16*gib {
		t.Fatalf("disk = %s", formatIEC(p.DiskBytes))
	}
	if _, err := normalizeScale(offloadScale{MemScaling: "cubic"}); err == nil {
		t.Fatal("unknown mem scaling accepted")
	}
}

func TestOffloadSamplesCountReapedChildrenCPU(t *testing.T) {
	recorder := &callbackRecorder{}
	m, root := newClassTestManager(t, recorder, nil)
	// The shell's CPU is spent in short-lived children that exit between
	// samples; only the shell's reaped-children counters keep it.
	script := `i=0; while [ $i -lt 15 ]; do awk 'BEGIN{for(k=0;k<100000;k++)s+=k}'; i=$((i+1)); done; sleep 0.5`
	job, err := m.submit(classOwner(root), offloadSubmission{Workload: "children", Command: []string{"sh", "-c", script}, WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return j.Status == "succeeded" })
	var live float64
	for _, s := range done.Profile.Samples {
		live = max(live, s.CPUSeconds)
	}
	if live < 0.5*done.Profile.CPUSeconds || live == 0 {
		t.Fatalf("live samples saw %.2f CPU-s of %.2f total; reaped children are missing", live, done.Profile.CPUSeconds)
	}
}

// The simulator starts each peer in its own session. Keep the fixture
// finite even when run against the old process-group-only controller.
func TestOffloadDetachedCancellation(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	m, cancel, root := newTestOffloadManager(t, &callbackRecorder{})
	defer cancel()
	owner := offloadOwner{IssueID: "issue", WorkDir: root}
	const script = `
import subprocess, sys
child = """
import os, signal, sys, time
signal.signal(signal.SIGTERM, signal.SIG_IGN)
with open(sys.argv[1], 'w', buffering=1) as f:
    print(os.getpid(), file=f)
    for i in range(400):
        print('CLOCK', i, file=f)
        time.sleep(.02)
"""
p = subprocess.Popen([sys.executable, '-c', child, sys.argv[1]], start_new_session=True)
p.wait()
`
	start := func(name string) *offloadJob {
		j, err := m.submit(owner, offloadSubmission{WorkDir: root, Command: []string{py, "-c", script, name}})
		if err != nil {
			t.Fatal(err)
		}
		waitOffload(t, m, j.ID, func(job *offloadJob) bool {
			f, err := os.Stat(filepath.Join(root, name))
			return err == nil && f.Size() > 20
		})
		return j
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	stop := func(j *offloadJob) {
		if _, err := m.requestCancel(j.ID); err != nil {
			t.Fatal(err)
		}
		waitOffload(t, m, j.ID, func(job *offloadJob) bool { return job.Status == "cancelled" && job.Callback.DeliveredAt != nil })
	}
	other := start("other")
	target := start("peer")
	stop(target)
	before, live := read("peer"), read("other")
	time.Sleep(160 * time.Millisecond)
	after := read("peer")
	if len(read("other")) <= len(live) {
		t.Error("unrelated job stopped writing")
	}
	stop(other)
	if after != before {
		t.Errorf("peer.log grew after cancellation: %d -> %d", len(before), len(after))
	}
	for _, name := range []string{"peer", "other"} {
		pid, _, _ := strings.Cut(read(name), "\n")
		if _, err := os.Stat("/proc/" + pid); !os.IsNotExist(err) {
			t.Errorf("detached writer %s still present", pid)
		}
	}
}

func TestOffloadDiskReserve(t *testing.T) {
	for _, atLaunch := range []bool{true, false} {
		t.Run(fmt.Sprintf("atLaunch=%t", atLaunch), func(t *testing.T) {
			probe := &fakeProbe{snap: roomyHost()}
			recorder := &callbackRecorder{}
			m, root := newClassTestManager(t, recorder, probe)
			low := roomyHost()
			low.DiskFree = 4 * gib
			if atLaunch {
				probe.set(low)
			}
			job, err := m.submit(classOwner(root), offloadSubmission{WorkDir: root, Command: []string{"sh", "-c", "printf CLOCK > peer.log; exec sleep 3"}})
			if err != nil {
				t.Fatal(err)
			}
			trace := filepath.Join(root, "peer.log")
			if !atLaunch {
				waitOffload(t, m, job.ID, func(j *offloadJob) bool { data, _ := os.ReadFile(trace); return string(data) == "CLOCK" })
				probe.set(low)
			}
			done := waitOffload(t, m, job.ID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) && j.Callback.DeliveredAt != nil })
			if done.Status != "failed" || done.Exit.Class != "disk_limit" || !strings.Contains(recorder.last.Content, "reserve") {
				t.Fatalf("exit %+v, callback %s", done.Exit, recorder.last.Content)
			}
			data, err := os.ReadFile(trace)
			if atLaunch && !os.IsNotExist(err) {
				t.Fatal("started despite low space")
			}
			if !atLaunch && string(data) != "CLOCK" {
				t.Fatal("partial trace was lost")
			}
		})
	}
}
