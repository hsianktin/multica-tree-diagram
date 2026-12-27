package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Placed jobs (DEMO1-1185).
//
// The server routes a job submitted with `--host` to this daemon in a compute
// report response. Its workdir and artifact root live under the shared root
// (/mnt/storage, NFS-mounted at the same path on every host). The shared
// namespace is not a working disk — reads from it can be slow and it hangs
// when the exporting host is down — so the daemon:
//
//  1. stages the workdir into local scratch (<offload root>/<job>/scratch),
//     recording each staged file's size and mtime;
//  2. runs the job in the scratch copy;
//  3. copies back to the shared artifact root every file the job created or
//     changed (a staged file whose size and mtime are unchanged is left
//     alone, so a newer edit on the shared side is never overwritten), then
//     the logs and the manifest;
//  4. removes the scratch copy once the copy-back succeeded.
//
// The callback carries the placement grant, which lets this daemon post on
// the submitting task's issue although it does not run that task.

const (
	defaultComputeSharedRoot = "/mnt/storage"
	// defaultStageMaxBytes bounds what one job may stage.
	defaultStageMaxBytes = int64(100) << 30
	// stageDiskReserve is kept free on the scratch disk.
	stageDiskReserve = int64(5) << 30
	stagedIndexFile  = "staged.json"
)

// computePlacement is one job the server placed here.
type computePlacement struct {
	JobID          string          `json:"job_id"`
	WorkspaceID    string          `json:"workspace_id"`
	OwnerIssueID   string          `json:"owner_issue_id"`
	OwnerAgentID   string          `json:"owner_agent_id"`
	OwnerAgentName string          `json:"owner_agent_name,omitempty"`
	OwnerTaskID    string          `json:"owner_task_id"`
	Grant          string          `json:"grant"`
	Job            json.RawMessage `json:"job"`
	Selection      json.RawMessage `json:"selection,omitempty"`
	CreatedAt      string          `json:"created_at,omitempty"`
}

// offloadTransfer records one staging or copy-back pass.
type offloadTransfer struct {
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Files       int        `json:"files"`
	Bytes       int64      `json:"bytes"`
	Skipped     int        `json:"skipped,omitempty"`
	Seconds     float64    `json:"seconds"`
	Error       string     `json:"error,omitempty"`
}

// offloadPlacement is what a placed job keeps about where it came from.
type offloadPlacement struct {
	JobID               string           `json:"job_id"`
	Grant               string           `json:"grant"`
	Selection           json.RawMessage  `json:"selection,omitempty"`
	SharedWorkDir       string           `json:"shared_workdir"`
	SharedArtifactRoot  string           `json:"shared_artifact_root"`
	ScratchDir          string           `json:"scratch_dir"`
	ScratchWorkDir      string           `json:"scratch_workdir"`
	ScratchArtifactRoot string           `json:"scratch_artifact_root"`
	Staging             *offloadTransfer `json:"staging,omitempty"`
	CopyBack            *offloadTransfer `json:"copy_back,omitempty"`
	// Published is set once the job's paths point at the shared copies.
	Published bool `json:"published,omitempty"`
}

func (job *offloadJob) placementGrant() (string, string) {
	if job.Placement == nil {
		return "", ""
	}
	return job.ID, job.Placement.Grant
}

// computeSharedRoot is the shared namespace placed jobs must live under:
// MULTICA_COMPUTE_SHARED_ROOT, else /mnt/storage. It is empty (placement
// disabled) when the directory does not exist.
func computeSharedRoot() string {
	root := strings.TrimSpace(os.Getenv("MULTICA_COMPUTE_SHARED_ROOT"))
	if root == "" {
		root = defaultComputeSharedRoot
	}
	if !filepath.IsAbs(root) {
		return ""
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return ""
	}
	return filepath.Clean(root)
}

func stageMaxBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("MULTICA_COMPUTE_STAGE_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultStageMaxBytes
}

// insideRoot reports whether path is root or below it, after resolving
// symlinks in both, so a link cannot lead a job out of the shared root.
func insideRoot(path, root string) (string, bool) {
	if !filepath.IsAbs(path) || root == "" {
		return "", false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || !(rel == "." || filepath.IsLocal(rel)) {
		return "", false
	}
	return filepath.Clean(path), true
}

// acceptPlacements takes the jobs the server routed here. An id this daemon
// already has is ignored, so a placement re-sent before the server saw it
// reported is harmless.
func (m *offloadManager) acceptPlacements(workspaceID string, places []computePlacement) {
	for _, p := range places {
		if p.JobID == "" || p.WorkspaceID != workspaceID {
			continue
		}
		if _, ok := m.get(p.JobID); ok {
			continue
		}
		if _, err := m.acceptPlacement(p); err != nil {
			m.logger.Warn("offload: placement rejected", "job", p.JobID, "error", err)
		}
	}
}

// acceptPlacement validates a placement and queues its job. A placement that
// cannot run is recorded as a failed job, so it is reported, the server stops
// re-sending it, and the submitter gets a callback saying why.
func (m *offloadManager) acceptPlacement(p computePlacement) (*offloadJob, error) {
	owner := offloadOwner{IssueID: p.OwnerIssueID, AgentID: p.OwnerAgentID, AgentName: p.OwnerAgentName, TaskID: p.OwnerTaskID, WorkspaceID: p.WorkspaceID}
	var in offloadSubmission
	if err := json.Unmarshal(p.Job, &in); err != nil {
		return m.rejectPlacement(p, owner, in, fmt.Errorf("invalid job: %w", err))
	}
	placed, err := m.planPlacement(p, &in)
	if err != nil {
		return m.rejectPlacement(p, owner, in, err)
	}
	job, err := m.create(owner, in, placed)
	if err != nil {
		return m.rejectPlacement(p, owner, in, err)
	}
	return job, nil
}

// planPlacement checks the shared paths and maps them onto scratch. Outputs
// given as absolute shared paths become relative to the artifact root.
func (m *offloadManager) planPlacement(p computePlacement, in *offloadSubmission) (*offloadPlacement, error) {
	shared := m.sharedRoot
	if shared == "" {
		return nil, errors.New("this daemon has no shared root; it cannot run placed jobs")
	}
	workdir, ok := insideRoot(in.WorkDir, shared)
	if !ok {
		return nil, fmt.Errorf("workdir %q is not an existing directory under the shared root %s", in.WorkDir, shared)
	}
	if info, err := os.Stat(workdir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("workdir %q is not a directory", in.WorkDir)
	}
	artifactRoot := in.ArtifactRoot
	if artifactRoot == "" {
		artifactRoot = workdir
	}
	artifactRoot = filepath.Clean(artifactRoot)
	if !filepath.IsAbs(artifactRoot) || !underPath(artifactRoot, shared) {
		return nil, fmt.Errorf("artifact root %q is not under the shared root %s", in.ArtifactRoot, shared)
	}
	if err := os.MkdirAll(artifactRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create artifact root: %w", err)
	}
	if _, ok := insideRoot(artifactRoot, shared); !ok {
		return nil, fmt.Errorf("artifact root %q is not under the shared root %s", in.ArtifactRoot, shared)
	}
	outputs := make([]string, 0, len(in.Outputs))
	for _, out := range in.Outputs {
		if filepath.IsAbs(out) {
			rel, err := filepath.Rel(artifactRoot, filepath.Clean(out))
			if err != nil || !filepath.IsLocal(rel) {
				return nil, fmt.Errorf("output %q must be inside the artifact root", out)
			}
			out = rel
		}
		outputs = append(outputs, out)
	}
	in.Outputs = outputs

	scratch := filepath.Join(m.root, p.JobID, "scratch")
	pl := &offloadPlacement{JobID: p.JobID, Grant: p.Grant, Selection: p.Selection, SharedWorkDir: workdir, SharedArtifactRoot: artifactRoot, ScratchDir: scratch, ScratchWorkDir: filepath.Join(scratch, "work")}
	if rel, err := filepath.Rel(workdir, artifactRoot); err == nil && (rel == "." || filepath.IsLocal(rel)) {
		pl.ScratchArtifactRoot = filepath.Join(pl.ScratchWorkDir, rel)
	} else {
		pl.ScratchArtifactRoot = filepath.Join(scratch, "artifacts")
	}
	return pl, nil
}

func underPath(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func (m *offloadManager) rejectPlacement(p computePlacement, owner offloadOwner, in offloadSubmission, cause error) (*offloadJob, error) {
	now := m.now()
	workload := strings.TrimSpace(in.Workload)
	if workload == "" && len(in.Command) > 0 {
		workload = filepath.Base(in.Command[0])
	}
	class := in.Class
	if class == "" {
		class = offloadClassTest
	}
	dir := filepath.Join(m.root, p.JobID)
	job := &offloadJob{Version: offloadStateVersion, ID: p.JobID, OwnerIssueID: owner.IssueID, OwnerAgentID: owner.AgentID, OwnerAgentName: owner.AgentName, OwnerTaskID: owner.TaskID, OwnerWorkspaceID: owner.WorkspaceID,
		Workload: workload, Command: append([]string(nil), in.Command...), WorkDir: in.WorkDir, ArtifactRoot: in.ArtifactRoot, CodeRevision: in.CodeRevision, Dirty: in.Dirty, Class: class,
		Status: "failed", Progress: "terminal", CreatedAt: now, CompletedAt: &now, HeartbeatAt: &now, StdoutPath: filepath.Join(dir, "stdout.log"), StderrPath: filepath.Join(dir, "stderr.log"),
		CancellationHandle: "offload:" + p.JobID, CallbackPolicy: in.Callback, Exit: &offloadExit{Class: "placement_rejected", Code: -1, Message: cause.Error()},
		Placement: &offloadPlacement{JobID: p.JobID, Grant: p.Grant, Selection: p.Selection, SharedWorkDir: in.WorkDir, SharedArtifactRoot: in.ArtifactRoot}}
	// A rejected gang part still names its gang, so the server ends the rest.
	job.Gang = in.Gang.public()
	if job.CallbackPolicy.MaxBytes <= 0 || job.CallbackPolicy.MaxBytes > offloadCallbackLimit {
		job.CallbackPolicy.MaxBytes = offloadCallbackLimit
	}
	if err := m.persist(job); err != nil {
		return nil, err
	}
	// Snapshot before publishing the job. Delivery mutates callback
	// state as soon as the job becomes visible.
	snapshot := copyJob(job)
	m.mu.Lock()
	m.jobs[job.ID] = job
	m.mu.Unlock()
	go m.deliver(job.ID)
	return snapshot, cause
}

// requeueStopped returns a job to the queue when the daemon stops under it.
func (m *offloadManager) requeueStopped(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.cancel, id)
	if job := m.jobs[id]; job != nil {
		job.Status, job.Progress = "queued", "daemon stopped; awaiting recovery"
		_ = m.persist(job)
	}
}

// stagedFile is the identity of a staged file: a scratch file still matching
// it was not touched by the job.
type stagedFile struct {
	Size    int64 `json:"s"`
	ModTime int64 `json:"m"`
}

// stagePlaced copies the shared workdir into scratch before the run. It is
// incremental, so a job recovered after a daemon restart re-stages cheaply.
// The run's clock starts after staging.
func (m *offloadManager) stagePlaced(ctx context.Context, id string) error {
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil || job.Placement == nil {
		m.mu.Unlock()
		return nil
	}
	pl := *job.Placement
	job.Progress = "staging inputs from " + pl.SharedWorkDir
	_ = m.persist(job)
	m.mu.Unlock()

	tr := &offloadTransfer{StartedAt: m.now()}
	staged, err := m.stageTree(ctx, pl, tr)
	done := m.now()
	tr.CompletedAt, tr.Seconds = &done, done.Sub(tr.StartedAt).Seconds()
	if err != nil {
		tr.Error = err.Error()
	} else if err = os.MkdirAll(pl.ScratchArtifactRoot, 0o755); err == nil {
		err = writeStagedIndex(pl.ScratchDir, staged)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	job = m.jobs[id]
	if job == nil || job.Placement == nil {
		return err
	}
	job.Placement.Staging = tr
	if err == nil {
		job.Progress = "process running"
		job.StartedAt, job.HeartbeatAt = &done, &done
	}
	_ = m.persist(job)
	return err
}

func (m *offloadManager) stageTree(ctx context.Context, pl offloadPlacement, tr *offloadTransfer) (map[string]stagedFile, error) {
	// Size it first: refuse what would not fit rather than fail half-way.
	var total int64
	err := filepath.WalkDir(pl.SharedWorkDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skipStaged(pl.SharedWorkDir, path, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("size workdir: %w", err)
	}
	if limit := stageMaxBytes(); total > limit {
		return nil, fmt.Errorf("workdir holds %s, more than the %s staging limit; point --workdir at a smaller directory", formatIEC(total), formatIEC(limit))
	}
	if host, err := m.probe.snapshot(m.root); err == nil && host.DiskFree > 0 && total+stageDiskReserve > host.DiskFree {
		return nil, fmt.Errorf("workdir holds %s but scratch has %s free (keeping %s spare)", formatIEC(total), formatIEC(host.DiskFree), formatIEC(stageDiskReserve))
	}
	staged := map[string]stagedFile{}
	err = copyTree(ctx, pl.SharedWorkDir, pl.ScratchWorkDir, func(path string, d fs.DirEntry) bool { return skipStaged(pl.SharedWorkDir, path, d) }, nil, func(rel string, info fs.FileInfo, copied bool) {
		staged[rel] = stagedFile{Size: info.Size(), ModTime: info.ModTime().UnixNano()}
		if copied {
			tr.Files++
			tr.Bytes += info.Size()
		} else {
			tr.Skipped++
		}
	})
	return staged, err
}

// skipStaged leaves out VCS metadata and earlier job manifests: provenance is
// recorded at submit, and neither is input to the computation.
func skipStaged(root, path string, d fs.DirEntry) bool {
	if path == root {
		return false
	}
	if d.Name() == ".git" {
		return true
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel == filepath.Join(".multica", "offloads")
}

func writeStagedIndex(dir string, staged map[string]stagedFile) error {
	raw, err := json.Marshal(staged)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, stagedIndexFile), raw, 0o600)
}

func readStagedIndex(dir string) map[string]stagedFile {
	raw, err := os.ReadFile(filepath.Join(dir, stagedIndexFile))
	if err != nil {
		return nil
	}
	var out map[string]stagedFile
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// sharedLogPaths are where a placed job's logs land on the shared side.
func (pl *offloadPlacement) sharedLogPaths() (string, string) {
	dir := filepath.Join(pl.SharedArtifactRoot, ".multica", "offloads")
	return filepath.Join(dir, pl.JobID+".stdout.log"), filepath.Join(dir, pl.JobID+".stderr.log")
}

// copyBackPlaced copies what the job wrote, and its logs, to the shared
// artifact root. It runs once, before the job is reported terminal.
func (m *offloadManager) copyBackPlaced(id string) {
	m.mu.Lock()
	job := m.jobs[id]
	if job == nil || job.Placement == nil || job.Placement.CopyBack != nil || job.Placement.ScratchArtifactRoot == "" {
		m.mu.Unlock()
		return
	}
	pl := *job.Placement
	stdoutPath, stderrPath := job.StdoutPath, job.StderrPath
	job.Progress = "copying artifacts back to " + pl.SharedArtifactRoot
	_ = m.persist(job)
	m.mu.Unlock()

	tr := &offloadTransfer{StartedAt: m.now()}
	err := m.copyBack(pl, stdoutPath, stderrPath, tr)
	done := m.now()
	tr.CompletedAt, tr.Seconds = &done, done.Sub(tr.StartedAt).Seconds()
	if err != nil {
		tr.Error = err.Error()
		m.logger.Warn("offload: copy-back failed; scratch kept", "job", id, "error", err)
	}
	m.mu.Lock()
	if job := m.jobs[id]; job != nil && job.Placement != nil {
		job.Placement.CopyBack = tr
		_ = m.persist(job)
	}
	m.mu.Unlock()
}

func (m *offloadManager) copyBack(pl offloadPlacement, stdoutPath, stderrPath string, tr *offloadTransfer) error {
	if _, err := os.Stat(pl.ScratchArtifactRoot); err == nil {
		staged := readStagedIndex(pl.ScratchDir)
		// Keys in the staged index are relative to the scratch workdir.
		prefix, err := filepath.Rel(pl.ScratchWorkDir, pl.ScratchArtifactRoot)
		if err != nil || !(prefix == "." || filepath.IsLocal(prefix)) {
			prefix, staged = "", nil
		}
		unchanged := func(rel string, info fs.FileInfo) bool {
			if staged == nil {
				return false
			}
			key := rel
			if prefix != "." && prefix != "" {
				key = filepath.Join(prefix, rel)
			}
			s, ok := staged[key]
			return ok && s.Size == info.Size() && s.ModTime == info.ModTime().UnixNano()
		}
		err = copyTree(context.Background(), pl.ScratchArtifactRoot, pl.SharedArtifactRoot, func(path string, d fs.DirEntry) bool {
			return d.Name() == ".git"
		}, unchanged, func(_ string, info fs.FileInfo, copied bool) {
			if copied {
				tr.Files++
				tr.Bytes += info.Size()
			} else {
				tr.Skipped++
			}
		})
		if err != nil {
			return err
		}
	}
	sharedOut, sharedErr := pl.sharedLogPaths()
	if err := os.MkdirAll(filepath.Dir(sharedOut), 0o755); err != nil {
		return err
	}
	for _, pair := range [][2]string{{stdoutPath, sharedOut}, {stderrPath, sharedErr}} {
		if _, err := os.Stat(pair[0]); err != nil {
			continue
		}
		n, err := copyFile(pair[0], pair[1], 0o644, time.Time{})
		if err != nil {
			return fmt.Errorf("copy log: %w", err)
		}
		tr.Files++
		tr.Bytes += n
	}
	return nil
}

// publishPlacedPaths switches a finished placed job's paths to the shared
// copies once the copy-back succeeded, so the manifest, the callback and the
// artifact list name files the submitter can open. It returns the scratch
// directory to remove, or "" to keep it. Called with m.mu held, after the
// artifacts were hashed from the local scratch copies.
func (job *offloadJob) publishPlacedPaths() string {
	pl := job.Placement
	if pl == nil || pl.Published || pl.CopyBack == nil || pl.CopyBack.Error != "" || pl.ScratchArtifactRoot == "" {
		return ""
	}
	sharedOut, sharedErr := pl.sharedLogPaths()
	remap := func(path string) string {
		switch path {
		case job.StdoutPath:
			return sharedOut
		case job.StderrPath:
			return sharedErr
		}
		if rel, err := filepath.Rel(pl.ScratchArtifactRoot, path); err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return filepath.Join(pl.SharedArtifactRoot, rel)
		}
		return path
	}
	for i := range job.Artifacts {
		job.Artifacts[i].Path = remap(job.Artifacts[i].Path)
	}
	job.ManifestPath = filepath.Join(pl.SharedArtifactRoot, ".multica", "offloads", job.ID+".json")
	job.StdoutPath, job.StderrPath = sharedOut, sharedErr
	job.WorkDir, job.ArtifactRoot = pl.SharedWorkDir, pl.SharedArtifactRoot
	job.ProgressPath = ""
	pl.Published = true
	return pl.ScratchDir
}

// copyTree mirrors src into dst. Regular files keep their mode and mtime and
// are copied only when dst differs in size or mtime; symlinks are recreated;
// other file types are skipped. skip prunes entries; unchanged, when set,
// skips files the caller knows need no copy. visit sees every regular file.
func copyTree(ctx context.Context, src, dst string, skip func(string, fs.DirEntry) bool, unchanged func(string, fs.FileInfo) bool, visit func(rel string, info fs.FileInfo, copied bool)) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if skip != nil && skip(path, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if cur, err := os.Readlink(target); err == nil && cur == link {
				return nil
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			if unchanged != nil && unchanged(rel, info) {
				if visit != nil {
					visit(rel, info, false)
				}
				return nil
			}
			if cur, err := os.Stat(target); err == nil && cur.Mode().IsRegular() && cur.Size() == info.Size() && cur.ModTime().Equal(info.ModTime()) {
				if visit != nil {
					visit(rel, info, false)
				}
				return nil
			}
			if _, err := copyFile(path, target, info.Mode().Perm(), info.ModTime()); err != nil {
				return err
			}
			if visit != nil {
				visit(rel, info, true)
			}
		}
		return nil
	})
}

// copyFile writes src to dst through a temporary file and rename. A zero
// mtime leaves the new file's mtime as written.
func copyFile(src, dst string, mode fs.FileMode, mtime time.Time) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".multica-*")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil && !mtime.IsZero() {
		err = os.Chtimes(tmp.Name(), mtime, mtime)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return 0, err
	}
	return n, nil
}
