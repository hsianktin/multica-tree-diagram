package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoadConfigComputeOnlyNeedsNoAgentCLI(t *testing.T) {
	prev := probeAgentCLIs
	probeAgentCLIs = func() map[string]AgentEntry {
		t.Fatal("compute-only startup probed agent CLIs")
		return nil
	}
	t.Cleanup(func() { probeAgentCLIs = prev })
	t.Setenv("HOME", t.TempDir())

	cfg, err := LoadConfig(Overrides{ComputeOnly: true, WorkspacesRoot: t.TempDir(), ServerURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("LoadConfig(compute-only) = %v", err)
	}
	if !cfg.ComputeOnly || len(cfg.Agents) != 0 {
		t.Fatalf("cfg.ComputeOnly = %v, agents = %v", cfg.ComputeOnly, cfg.Agents)
	}
}

type computeOnlyFakeServer struct {
	mu      sync.Mutex
	paths   []string
	reports []computeReportRequest
}

func (s *computeOnlyFakeServer) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.paths = append(s.paths, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	switch r.URL.Path {
	case "/api/daemon/workspaces":
		_ = json.NewEncoder(w).Encode([]WorkspaceInfo{{ID: "ws-1", Name: "one"}, {ID: "ws-2", Name: "two"}})
	case "/api/daemon/compute/report":
		var rep computeReportRequest
		_ = json.Unmarshal(body, &rep)
		s.mu.Lock()
		s.reports = append(s.reports, rep)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(computeReportResponse{Cancel: []string{}})
	default:
		http.NotFound(w, r)
	}
}

func (s *computeOnlyFakeServer) snapshot() ([]string, []computeReportRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...), append([]computeReportRequest(nil), s.reports...)
}

// A compute-only daemon reports its host to every workspace and never touches
// the runtime registration, heartbeat or task-claim endpoints.
func TestComputeOnlyDaemonReportsHostAndNeverRegistersOrClaims(t *testing.T) {
	fake := &computeOnlyFakeServer{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	root := t.TempDir()
	d := New(Config{ServerBaseURL: srv.URL, DaemonID: "daemon-lab-b", ComputeOnly: true, WorkspacesRoot: root}, offloadTestLogger())
	d.client.SetToken("mul_test")
	d.offloads.env = &fingerprintCache{every: time.Hour, compute: func() *envFingerprint {
		return &envFingerprint{OS: "linux", Arch: "amd64", CPUModel: "Test CPU", ISALevel: "x86-64-v4", Tools: map[string]string{"julia": "1.11.3"}, At: time.Now()}
	}}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := d.offloads.start(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.runComputeOnly(ctx, ln) }()

	deadline := time.Now().Add(5 * time.Second)
	var reports []computeReportRequest
	for time.Now().Before(deadline) {
		if _, reports = fake.snapshot(); len(reports) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !d.ready.Load() {
		t.Error("compute-only daemon never reported ready")
	}
	cancel()
	if err := <-done; err != nil && err != context.Canceled {
		t.Fatalf("runComputeOnly = %v", err)
	}

	paths, reports := fake.snapshot()
	if len(reports) < 2 {
		t.Fatalf("got %d compute reports, want one per workspace; requests = %v", len(reports), paths)
	}
	seen := map[string]bool{}
	for _, rep := range reports {
		seen[rep.WorkspaceID] = true
		if !rep.ComputeOnly || !rep.Host.ComputeOnly || rep.DaemonID != "daemon-lab-b" {
			t.Fatalf("report = %+v, want compute_only from daemon-lab-b", rep)
		}
		if rep.Host.Fingerprint == nil || rep.Host.Fingerprint.ISALevel != "x86-64-v4" || rep.Host.Fingerprint.Tools["julia"] != "1.11.3" {
			t.Fatalf("host fingerprint = %+v", rep.Host.Fingerprint)
		}
	}
	if !seen["ws-1"] || !seen["ws-2"] {
		t.Fatalf("reported workspaces = %v, want ws-1 and ws-2", seen)
	}
	for _, p := range paths {
		for _, forbidden := range []string{"/register", "/heartbeat", "/claim", "/tasks/", "/recover-orphans", "/runtime-profiles"} {
			if strings.Contains(p, forbidden) {
				t.Fatalf("compute-only daemon called %s; all requests = %v", p, paths)
			}
		}
	}
	if len(d.allRuntimeIDs()) != 0 {
		t.Fatalf("runtime ids = %v, want none", d.allRuntimeIDs())
	}
}

func TestX86ISALevel(t *testing.T) {
	v2 := []string{"cx16", "lahf_lm", "popcnt", "sse4_1", "sse4_2", "ssse3"}
	v3 := append(append([]string{}, v2...), "avx", "avx2", "bmi1", "bmi2", "f16c", "fma", "abm", "movbe", "xsave")
	v4 := append(append([]string{}, v3...), "avx512f", "avx512bw", "avx512cd", "avx512dq", "avx512vl")
	set := func(names []string) map[string]bool {
		m := map[string]bool{"fpu": true}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	for _, tc := range []struct {
		flags []string
		want  string
	}{{nil, "x86-64-v1"}, {v2, "x86-64-v2"}, {v3, "x86-64-v3"}, {v4, "x86-64-v4"}, {append(append([]string{}, v3...), "avx512f"), "x86-64-v3"}} {
		if got := x86ISALevel(set(tc.flags)); got != tc.want {
			t.Errorf("x86ISALevel(%v) = %q, want %q", tc.flags, got, tc.want)
		}
	}
	if got := x86ISALevel(nil); got != "" {
		t.Errorf("x86ISALevel(nil) = %q, want empty", got)
	}
}

func TestReadCPUInfoAndVersions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cpuinfo")
	content := "processor\t: 0\nmodel name\t: AMD Ryzen 9 7945HX with Radeon Graphics\nflags\t\t: fpu avx2 avx512f\n\nprocessor\t: 1\nmodel name\t: other\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	model, flags := readCPUInfo(path)
	if model != "AMD Ryzen 9 7945HX with Radeon Graphics" || !flags["avx512f"] || !flags["avx2"] {
		t.Fatalf("readCPUInfo = %q, %v", model, flags)
	}
	for in, want := range map[string]string{
		"julia version 1.11.3\n": "1.11.3",
		"Python 3.12.3\n":        "3.12.3",
		"v22.11.0\n":             "22.11.0",
		"glibc 2.39\n":           "2.39",
		"no version here":        "",
	} {
		if got := firstVersion(in); got != want {
			t.Errorf("firstVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// A job records the fingerprint it started under, and the compute report
// carries it with the job's code revision.
func TestOffloadJobRecordsFingerprint(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	manager.env = &fingerprintCache{every: time.Hour, compute: func() *envFingerprint {
		return &envFingerprint{OS: "linux", Arch: "amd64", ISALevel: "x86-64-v3", Tools: map[string]string{"julia": "1.11.3"}, At: time.Now()}
	}}
	job, err := manager.submit(offloadOwner{IssueID: "issue-f", AgentID: "agent-f", TaskID: "task-f", WorkspaceID: "ws-f", WorkDir: root}, offloadSubmission{Workload: "fp", Command: []string{"true"}, WorkDir: root, CodeRevision: "abc123", Dirty: true})
	if err != nil {
		t.Fatal(err)
	}
	waitOffload(t, manager, job.ID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	got, _ := manager.get(job.ID)
	if got.Fingerprint.ISALevel != "x86-64-v3" || got.Fingerprint.Tools["julia"] != "1.11.3" {
		t.Fatalf("job fingerprint = %+v", got.Fingerprint)
	}
	reports := manager.buildComputeReports([]string{"ws-f"}, "daemon-f", false, time.Now())
	if len(reports) != 1 || len(reports[0].Jobs) != 1 {
		t.Fatalf("reports = %+v", reports)
	}
	rj := reports[0].Jobs[0]
	if rj.Fingerprint == nil || rj.Fingerprint.ISALevel != "x86-64-v3" || rj.CodeRevision != "abc123" || !rj.Dirty {
		t.Fatalf("reported job = %+v", rj)
	}
}
