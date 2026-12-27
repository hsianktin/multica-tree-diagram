package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testGangCookie = "abcdEFGH12345678"

// fakeJulia writes a stand-in for `julia --worker`: it prints the line a
// real worker prints once it listens, then waits like a connected worker.
func fakeJulia(t *testing.T, dir string, port0 int) string {
	t.Helper()
	path := filepath.Join(dir, "fake-julia")
	script := `#!/bin/sh
case "$*" in *--worker=` + testGangCookie + `*) ;; *) echo "bad args: $*" >&2; exit 9;; esac
n=$(ls "$MULTICA_GANG_DIR" | grep -c '\.log$')
echo "julia_worker:$((` + strconv.Itoa(port0) + ` + n))#$MULTICA_GANG_BIND"
exec sleep 30
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func gangFixture(role, masterID string, members []offloadGangMember, dir string) map[string]any {
	ms := make([]map[string]any, 0, len(members))
	for _, m := range members {
		ms = append(ms, map[string]any{"job_id": m.JobID, "host": m.Host, "workers": m.Workers})
	}
	return map[string]any{"id": "99999999-9999-4999-8999-999999999999", "role": role, "master_job_id": masterID, "dir": dir, "members": ms, "cookie": testGangCookie}
}

func pidAlive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	// A zombie is gone for our purpose.
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(raw))
	return len(fields) > 2 && fields[2] != "Z"
}

// A worker group runs its julia workers as the job's own process tree: it
// publishes their endpoints on the shared root, reserves (without pinning)
// one core per worker, profiles them, and cancelling it kills every worker.
func TestGangWorkerGroupPublishesEndpointsAndCancelKillsWorkers(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	t.Setenv("MULTICA_COMPUTE_GANG_BIND", "127.0.0.1")
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "proj")
	writeShared(t, filepath.Join(work, "main.jl"), "# master")
	gangDir := filepath.Join(work, ".multica", "offloads", "gangs", "g1")
	julia := fakeJulia(t, root, 9300)

	workerID := "22222222-2222-4222-8222-222222222222"
	g := gangFixture(gangRoleWorker, "11111111-1111-4111-8111-111111111111", []offloadGangMember{{JobID: workerID, Host: "lab-b", Workers: 2}}, gangDir)
	g["workers"], g["julia"], g["exeflags"] = 2, julia, []string{"--startup-file=no"}
	p := placementFixture(t, workerID, map[string]any{"workload": "fit/workers", "class": "worker", "command": []string{"julia", "--worker"}, "workdir": work, "artifact_root": work, "gang": g, "callback": map[string]any{"wake_agent": false}})
	job, err := manager.acceptPlacement(p)
	if err != nil {
		t.Fatal(err)
	}
	if job.Prediction == nil || job.Prediction.Cores != 2 || job.Command[0] != "/bin/bash" {
		t.Fatalf("worker job = %+v prediction=%+v", job, job.Prediction)
	}

	endpoints := filepath.Join(gangDir, workerID+".endpoints")
	deadline := time.Now().Add(15 * time.Second)
	for {
		raw, err := os.ReadFile(endpoints)
		if err == nil {
			lines := strings.Fields(strings.TrimSpace(string(raw)))
			if len(lines) != 4 || lines[0] != "127.0.0.1" {
				t.Fatalf("endpoints = %q", raw)
			}
			break
		}
		if time.Now().After(deadline) {
			stderr, _ := os.ReadFile(filepath.Join(manager.root, workerID, "stderr.log"))
			t.Fatalf("no endpoints file: %v; stderr=%s", err, stderr)
		}
		time.Sleep(50 * time.Millisecond)
	}

	running := waitOffload(t, manager, workerID, func(j *offloadJob) bool {
		return j.Status == "running" && j.Profile != nil && j.Profile.PeakProcesses >= 3
	})
	if running.Profile.PinnedCPU != nil {
		t.Fatalf("worker group pinned to cpu %d; gang workers are reserved, not pinned", *running.Profile.PinnedCPU)
	}
	if running.Admission == nil || running.Admission.Decision != admissionAdmitted {
		t.Fatalf("admission = %+v", running.Admission)
	}
	// The cookie is in the job's private state, never in the manifest.
	if manifest, _ := os.ReadFile(running.ManifestPath); strings.Contains(string(manifest), testGangCookie) {
		t.Fatalf("manifest %s carries the cluster cookie", running.ManifestPath)
	}
	if info, err := os.Stat(filepath.Join(manager.root, workerID, gangCookieFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cookie file: %v %v", info, err)
	}

	stdout, _ := os.ReadFile(filepath.Join(manager.root, workerID, "stdout.log"))
	var pids []int
	for _, line := range strings.Split(string(stdout), "\n") {
		if rest, ok := strings.CutPrefix(line, "started 2 workers: "); ok {
			for _, f := range strings.Fields(rest) {
				pid, _ := strconv.Atoi(f)
				pids = append(pids, pid)
			}
		}
	}
	if len(pids) != 2 || !pidAlive(pids[0]) || !pidAlive(pids[1]) {
		t.Fatalf("worker pids %v from stdout %q", pids, stdout)
	}

	if _, err := manager.requestCancel(workerID); err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, manager, workerID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "cancelled" {
		t.Fatalf("status = %s", done.Status)
	}
	for _, pid := range pids {
		deadline := time.Now().Add(5 * time.Second)
		for pidAlive(pid) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if pidAlive(pid) {
			t.Fatalf("worker pid %d survived the cancel", pid)
		}
	}
	// A cancelled worker group stays quiet; its master reports the gang.
	time.Sleep(100 * time.Millisecond)
	if n := recorder.count(); n != 0 {
		t.Fatalf("worker group posted %d callbacks", n)
	}
}

// The master runs with the gang's environment and the Julia helper, and its
// callback names the worker groups.
func TestGangMasterGetsHelperAndEnvironment(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "proj")
	writeShared(t, filepath.Join(work, "out", ".keep"), "")
	gangDir := filepath.Join(work, ".multica", "offloads", "gangs", "g2")
	masterID := "33333333-3333-4333-8333-333333333333"
	members := []offloadGangMember{{JobID: "44444444-4444-4444-8444-444444444444", Host: "lab-b", Workers: 8}, {JobID: "55555555-5555-4555-8555-555555555555", Host: "demo1", Workers: 4}}
	script := `grep -q 'module MulticaGang' "$MULTICA_GANG_JL" || exit 3
test "$MULTICA_GANG_COOKIE" = "` + testGangCookie + `" || exit 4
test -d "$MULTICA_GANG_DIR" || exit 5
echo "$MULTICA_GANG_ROLE $MULTICA_GANG_MEMBERS" > out/env.txt`
	p := placementFixture(t, masterID, map[string]any{"workload": "fit", "command": []string{"sh", "-c", script}, "workdir": work, "artifact_root": work, "gang": gangFixture(gangRoleMaster, masterID, members, gangDir), "callback": map[string]any{"wake_agent": true}})
	if _, err := manager.acceptPlacement(p); err != nil {
		t.Fatal(err)
	}
	done := waitOffload(t, manager, masterID, func(j *offloadJob) bool { return terminalOffloadStatus(j.Status) })
	if done.Status != "succeeded" {
		raw, _ := os.ReadFile(done.StderrPath)
		t.Fatalf("status = %s exit = %+v stderr = %s", done.Status, done.Exit, raw)
	}
	want := "master 44444444-4444-4444-8444-444444444444=8@lab-b,55555555-5555-4555-8555-555555555555=4@demo1"
	if got := strings.TrimSpace(readShared(t, filepath.Join(work, "out", "env.txt"))); got != want {
		t.Fatalf("env = %q, want %q", got, want)
	}
	if done.Gang == nil || done.Gang.Cookie != "" || len(done.Gang.Members) != 2 {
		t.Fatalf("gang = %+v", done.Gang)
	}
	deadline := time.Now().Add(5 * time.Second)
	for recorder.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if body := recorder.snapshot()[0].Content; !strings.Contains(body, "12 workers, 8 on lab-b (`44444444`), 4 on demo1 (`55555555`)") {
		t.Fatalf("callback = %s", body)
	}
}

// A worker job is only accepted as part of a placed gang, and a malformed
// gang is rejected with a callback naming it so the server ends the rest.
func TestGangRejectsInvalidParts(t *testing.T) {
	recorder := &callbackRecorder{}
	manager, cancel, root := newTestOffloadManager(t, recorder)
	defer cancel()
	shared := filepath.Join(root, "storage")
	manager.sharedRoot = shared
	work := filepath.Join(shared, "proj")
	writeShared(t, filepath.Join(work, "main.jl"), "")
	gangDir := filepath.Join(work, ".multica", "offloads", "gangs", "g3")

	lone := placementFixture(t, "66666666-6666-4666-8666-666666666666", map[string]any{"class": "worker", "command": []string{"julia"}, "workdir": work, "artifact_root": work})
	if _, err := manager.acceptPlacement(lone); err == nil || !strings.Contains(err.Error(), "must belong to a gang") {
		t.Fatalf("lone worker err = %v", err)
	}
	badCookie := gangFixture(gangRoleWorker, "m", []offloadGangMember{{JobID: "w", Host: "h", Workers: 1}}, gangDir)
	badCookie["cookie"], badCookie["workers"] = "short", 1
	bad := placementFixture(t, "77777777-7777-4777-8777-777777777777", map[string]any{"class": "worker", "command": []string{"julia"}, "workdir": work, "artifact_root": work, "gang": badCookie})
	job, err := manager.acceptPlacement(bad)
	if err == nil || !strings.Contains(err.Error(), "cookie") {
		t.Fatalf("bad cookie err = %v", err)
	}
	if job == nil || job.Status != "failed" || job.Gang == nil || job.Gang.ID == "" || job.Gang.Cookie != "" {
		t.Fatalf("rejected part = %+v gang=%+v", job, job.Gang)
	}
	outside := gangFixture(gangRoleWorker, "m", []offloadGangMember{{JobID: "w", Host: "h", Workers: 1}}, filepath.Join(root, "elsewhere"))
	outside["workers"] = 1
	if _, err := manager.acceptPlacement(placementFixture(t, "88888888-8888-4888-8888-888888888888", map[string]any{"class": "worker", "command": []string{"julia"}, "workdir": work, "artifact_root": work, "gang": outside})); err == nil || !strings.Contains(err.Error(), "gang dir") {
		t.Fatalf("outside gang dir err = %v", err)
	}
	// Rejections that never ran post a callback, unlike a cancelled group.
	deadline := time.Now().Add(5 * time.Second)
	for recorder.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := recorder.count(); n != 3 {
		t.Fatalf("callbacks = %d, want 3", n)
	}
}

func TestAdmitGangNowTurnsWaitingIntoRejection(t *testing.T) {
	adm := admitGangNow(offloadAdmission{Decision: admissionWaiting, Reason: "needs 8 cores; 2 free after running compute jobs"})
	if adm.Decision != admissionRejected || !strings.Contains(adm.Reason, "start together or not at all") {
		t.Fatalf("adm = %+v", adm)
	}
	if got := admitGangNow(offloadAdmission{Decision: admissionAdmitted}); got.Decision != admissionAdmitted {
		t.Fatalf("admitted became %+v", got)
	}
}
