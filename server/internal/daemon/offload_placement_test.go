package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func placementFixture(t *testing.T, jobID string, job map[string]any) computePlacement {
	t.Helper()
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	return computePlacement{JobID: jobID, WorkspaceID: "ws-1", OwnerIssueID: "issue-1", OwnerAgentID: "agent-1", OwnerAgentName: "claude-demo1", OwnerTaskID: "task-1", Grant: "grant-" + jobID, Job: raw, Selection: json.RawMessage(`{"reason":"requested host lab-b"}`)}
}

func writeShared(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readShared(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A placed job runs in a scratch copy of the shared workdir and copies back
// only what it created or changed, then its logs and manifest.
func TestPlacedJobStagesRunsInScratchAndCopiesBack(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "proj")
	writeShared(t, filepath.Join(work, "input.txt"), "41")
	writeShared(t, filepath.Join(work, "notes.txt"), "original")
	writeShared(t, filepath.Join(work, ".git", "HEAD"), "ref: refs/heads/main")

	// The job checks it runs off the shared tree, doubles the input, and
	// sleeps so the test can edit a shared file meanwhile.
	script := `case "$PWD" in ` + shared + `*) echo "ran on shared tree" >&2; exit 3;; esac
test -e .git && { echo ".git was staged" >&2; exit 4; }
echo $(( $(cat input.txt) * 2 )) > out/result.txt
echo "job stdout"
sleep 0.5`
	writeShared(t, filepath.Join(work, "out", ".keep"), "")
	p := placementFixture(t, "11111111-1111-4111-8111-111111111111", map[string]any{"workload": "double", "command": []string{"sh", "-c", script}, "workdir": work, "artifact_root": work, "outputs": []string{filepath.Join(work, "out", "result.txt")}, "callback": map[string]any{"wake_agent": true}})
	job, err := manager.acceptPlacement(p)
	if err != nil {
		t.Fatal(err)
	}
	if job.ID != p.JobID || job.Placement == nil || !strings.HasPrefix(job.WorkDir, manager.root) {
		t.Fatalf("job = %+v", job)
	}
	waitOffload(t, manager, p.JobID, func(j *offloadJob) bool { return j.Status == "running" && j.Placement.Staging != nil })
	// Edited on the shared side during the run: the stale staged copy must
	// not overwrite it.
	time.Sleep(50 * time.Millisecond)
	writeShared(t, filepath.Join(work, "notes.txt"), "edited during the run")

	done := waitOffload(t, manager, p.JobID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "succeeded" {
		raw, _ := os.ReadFile(filepath.Join(manager.root, p.JobID, "stderr.log"))
		t.Fatalf("status = %s exit = %+v stderr = %s", done.Status, done.Exit, raw)
	}
	if got := strings.TrimSpace(readShared(t, filepath.Join(work, "out", "result.txt"))); got != "82" {
		t.Fatalf("result = %q", got)
	}
	if got := readShared(t, filepath.Join(work, "notes.txt")); got != "edited during the run" {
		t.Fatalf("copy-back overwrote a shared edit: notes = %q", got)
	}
	pl := done.Placement
	if pl.Staging == nil || pl.Staging.Error != "" || pl.Staging.Files < 3 || pl.CopyBack == nil || pl.CopyBack.Error != "" {
		t.Fatalf("placement = %+v staging=%+v copyback=%+v", pl, pl.Staging, pl.CopyBack)
	}
	// result.txt, the scratch manifest, and two logs; not notes or input.
	if pl.CopyBack.Files != 4 {
		t.Fatalf("copy-back files = %d, want 4 (%+v)", pl.CopyBack.Files, pl.CopyBack)
	}
	if done.WorkDir != work || done.ArtifactRoot != work || done.ManifestPath != filepath.Join(work, ".multica", "offloads", p.JobID+".json") {
		t.Fatalf("paths not published: workdir=%s artifact=%s manifest=%s", done.WorkDir, done.ArtifactRoot, done.ManifestPath)
	}
	if got := readShared(t, done.StdoutPath); !strings.Contains(got, "job stdout") || !strings.HasPrefix(done.StdoutPath, work) {
		t.Fatalf("stdout %s = %q", done.StdoutPath, got)
	}
	var manifest offloadJob
	if err := json.Unmarshal([]byte(readShared(t, done.ManifestPath)), &manifest); err != nil || manifest.Status != "succeeded" {
		t.Fatalf("shared manifest = %+v err=%v", manifest, err)
	}
	foundResult := false
	for _, a := range done.Artifacts {
		if !strings.HasPrefix(a.Path, work) {
			t.Fatalf("artifact path %s not on the shared root", a.Path)
		}
		foundResult = foundResult || a.Path == filepath.Join(work, "out", "result.txt")
	}
	if !foundResult {
		t.Fatalf("artifacts = %+v", done.Artifacts)
	}
	if _, err := os.Stat(pl.ScratchDir); !os.IsNotExist(err) {
		t.Fatalf("scratch %s not removed: %v", pl.ScratchDir, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for recorder.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	d := recorder.snapshot()
	if len(d) == 0 || d[0].Grant != p.Grant || d[0].JobID != p.JobID || d[0].TaskID != "task-1" || !strings.Contains(d[0].Content, done.ManifestPath) {
		t.Fatalf("deliveries = %+v", d)
	}

	// The server re-sends a placement until it sees it reported; a second
	// copy must not start another run.
	manager.acceptPlacements("ws-1", []computePlacement{p})
	again, _ := manager.get(p.JobID)
	if again.Attempts != 1 || again.Status != "succeeded" {
		t.Fatalf("re-sent placement changed the job: %+v", again)
	}
}

// An artifact root outside the workdir starts empty in scratch and is copied
// back whole.
func TestPlacedJobSeparateArtifactRoot(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "code")
	art := filepath.Join(shared, "results", "run1")
	writeShared(t, filepath.Join(work, "x"), "7")
	p := placementFixture(t, "22222222-2222-4222-8222-222222222222", map[string]any{"command": []string{"sh", "-c", `cat x > "$MULTICA_COMPUTE_ARTIFACT_ROOT/y"`}, "workdir": work, "artifact_root": art, "outputs": []string{"y"}})
	if _, err := manager.acceptPlacement(p); err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, manager, p.JobID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "succeeded" {
		t.Fatalf("status = %s exit = %+v", done.Status, done.Exit)
	}
	if got := readShared(t, filepath.Join(art, "y")); got != "7" {
		t.Fatalf("y = %q", got)
	}
	if _, err := os.Stat(filepath.Join(work, "y")); !os.IsNotExist(err) {
		t.Fatalf("output leaked into the workdir")
	}
}

// Workdirs outside the shared root, or reaching out of it through a symlink,
// are rejected; the rejection is a failed job with a callback, so the server
// stops re-sending it and the submitter learns why.
func TestPlacementRejectsPathsOutsideSharedRoot(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	outside := filepath.Join(root, "home", "proj")
	writeShared(t, filepath.Join(outside, "f"), "x")
	writeShared(t, filepath.Join(shared, "ok", "f"), "x")
	if err := os.Symlink(outside, filepath.Join(shared, "escape")); err != nil {
		t.Fatal(err)
	}
	manager.sharedRoot = shared

	cases := map[string]map[string]any{
		"33333333-3333-4333-8333-333333333331": {"command": []string{"true"}, "workdir": outside},
		"33333333-3333-4333-8333-333333333332": {"command": []string{"true"}, "workdir": filepath.Join(shared, "escape")},
		"33333333-3333-4333-8333-333333333333": {"command": []string{"true"}, "workdir": filepath.Join(shared, "ok", "..", "..", "home", "proj")},
		"33333333-3333-4333-8333-333333333334": {"command": []string{"true"}, "workdir": filepath.Join(shared, "ok"), "artifact_root": outside},
	}
	for id, job := range cases {
		_, err := manager.acceptPlacement(placementFixture(t, id, job))
		if err == nil {
			t.Fatalf("%s: accepted %v", id, job)
		}
		got, ok := manager.get(id)
		if !ok || got.Status != "failed" || got.Exit == nil || got.Exit.Class != "placement_rejected" || !strings.Contains(got.Exit.Message, "shared root") {
			t.Fatalf("%s: job = %+v exit = %+v", id, got, got.Exit)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for recorder.count() < len(cases) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	for _, d := range recorder.snapshot() {
		if d.Grant == "" || !strings.Contains(d.Content, "placement_rejected") {
			t.Fatalf("rejection delivery = %+v", d)
		}
	}
	if recorder.count() != len(cases) {
		t.Fatalf("callbacks = %d", recorder.count())
	}

	// No shared root at all: nothing can be placed.
	manager.sharedRoot = ""
	const lastID = "33333333-3333-4333-8333-333333333335"
	if _, err := manager.acceptPlacement(placementFixture(t, lastID, map[string]any{"command": []string{"true"}, "workdir": filepath.Join(shared, "ok")})); err == nil {
		t.Fatal("accepted without a shared root")
	}
	// The callback persists its receipt in the temporary queue.
	waitOffload(t, manager, lastID, func(job *offloadJob) bool { return job.Callback.DeliveredAt != nil })
}

// The report advertises placement only when the shared root exists, and
// carries each placed job's shared paths.
func TestComputeReportAdvertisesPlacement(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	manager.sharedRoot = ""
	reps := manager.buildComputeReports([]string{"ws-1"}, "d", true, time.Now())
	if len(reps) != 1 || reps[0].AcceptsPlacement {
		t.Fatalf("report without shared root = %+v", reps)
	}
	shared := filepath.Join(root, "storage")
	writeShared(t, filepath.Join(shared, "w", "f"), "x")
	manager.sharedRoot = shared
	p := placementFixture(t, "44444444-4444-4444-8444-444444444444", map[string]any{"command": []string{"true"}, "workdir": filepath.Join(shared, "w")})
	if _, err := manager.acceptPlacement(p); err != nil {
		t.Fatal(err)
	}
	waitOffload(t, manager, p.JobID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	reps = manager.buildComputeReports([]string{"ws-1"}, "d", true, time.Now())
	if len(reps) != 1 || !reps[0].AcceptsPlacement || reps[0].SharedRoot != shared || len(reps[0].Jobs) != 1 {
		t.Fatalf("report = %+v", reps)
	}
	pl := reps[0].Jobs[0].Placement
	if pl == nil || pl.SharedWorkDir != filepath.Join(shared, "w") || pl.Reason != "requested host lab-b" || pl.Staging == nil || pl.CopyBack == nil {
		t.Fatalf("placement report = %+v", pl)
	}
}

// A production run placed after a placed test run is admitted from that
// test's profile on this host and runs in its own scratch copy.
func TestPlacedProductionFromPlacedTest(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "sweep")
	writeShared(t, filepath.Join(work, "n"), "3")
	test := placementFixture(t, "55555555-5555-4555-8555-555555555551", map[string]any{"workload": "sweep", "command": []string{"sh", "-c", `echo test > t.out`}, "workdir": work, "class": "test"})
	if _, err := manager.acceptPlacement(test); err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, manager, test.JobID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "succeeded" || done.Profile == nil {
		t.Fatalf("test run = %s %+v", done.Status, done.Exit)
	}
	prod := placementFixture(t, "55555555-5555-4555-8555-555555555552", map[string]any{"workload": "sweep", "command": []string{"sh", "-c", `echo prod > p.out`}, "workdir": work, "class": "production", "from_test": test.JobID,
		"scale": map[string]any{"cores": 2, "size_factor": 1, "replicas": 2, "mem_scaling": "linear", "time_scaling": "linear"}})
	job, err := manager.acceptPlacement(prod)
	if err != nil {
		t.Fatal(err)
	}
	if job.Prediction == nil || job.FromTest != test.JobID {
		t.Fatalf("production = %+v", job)
	}
	done = waitOffload(t, manager, prod.JobID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "succeeded" || done.Actual == nil || done.Admission == nil || done.Admission.Decision != admissionAdmitted {
		t.Fatalf("production run = %s exit=%+v admission=%+v", done.Status, done.Exit, done.Admission)
	}
	if got := strings.TrimSpace(readShared(t, filepath.Join(work, "p.out"))); got != "prod" {
		t.Fatalf("p.out = %q", got)
	}
	// A production run citing a test this daemon never ran is refused.
	bad := placementFixture(t, "55555555-5555-4555-8555-555555555553", map[string]any{"workload": "sweep", "command": []string{"true"}, "workdir": work, "class": "production", "from_test": "elsewhere",
		"scale": map[string]any{"cores": 1, "size_factor": 1, "replicas": 1}})
	if _, err := manager.acceptPlacement(bad); err == nil {
		t.Fatal("production from an unknown test accepted")
	}
}
