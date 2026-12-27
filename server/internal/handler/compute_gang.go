package handler

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Multi-host Julia gang jobs (DEMO1-1186).
//
// `multica compute submit --workers lab-b=8 --workers demo1=4 -- julia
// main.jl` places one master job (the command, on --host or the submitting
// host) and one worker group per --workers entry. Each worker group is a job
// of class "worker" on its host's daemon, which launches the group's
// `julia --worker` processes as that job's process tree: their cores are
// reserved by admission, they are profiled on their own host, and
// cancelling the job kills them. The master's script connects to them with
// the helper its daemon provides (include(ENV["MULTICA_GANG_JL"]);
// MulticaGang.addprocs()).
//
// Admission is all-or-nothing. Every host is checked here before anything is
// queued (online, accepts placement, shared root, the master's Julia
// version, and enough unreserved cores and memory); one that fails rejects
// the whole gang. A daemon then starts each part at once or fails it, and
// the store ends the rest of a gang whose master finished or one of whose
// worker groups failed (cascadeGangsLocked), so no part outlives the gang.

const (
	computeGangMaxGroups  = 8
	computeGangMaxWorkers = 256
	// Distributed.jl caps the cluster cookie at 16 bytes.
	computeGangCookieLen = 16
	computeGangMemMargin = 0.25
)

// computeGangWorkersRequest is one --workers HOST=N entry.
type computeGangWorkersRequest struct {
	Host    string `json:"host"`
	Workers int    `json:"workers"`
}

// computeJobGang is a job's part in a gang, as daemons report it.
type computeJobGang struct {
	ID             string              `json:"id"`
	Role           string              `json:"role"`
	MasterJobID    string              `json:"master_job_id"`
	MasterHost     string              `json:"master_host,omitempty"`
	Dir            string              `json:"dir,omitempty"`
	Members        []computeGangMember `json:"members,omitempty"`
	Workers        int                 `json:"workers,omitempty"`
	Julia          string              `json:"julia,omitempty"`
	ExeFlags       []string            `json:"exeflags,omitempty"`
	WorkerRSSBytes int64               `json:"worker_rss_bytes,omitempty"`
}

type computeGangMember struct {
	JobID   string `json:"job_id"`
	Host    string `json:"host"`
	Workers int    `json:"workers"`
}

func newComputeGangCookie() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, computeGangCookieLen)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

// reservableCores is what admission on the host still has unreserved: CPUs
// minus the cores running compute jobs hold minus what is placed there and
// not picked up yet. Unlike FreeCores it ignores load from outside compute,
// matching what the daemon's admission counts.
func (s *ComputeStore) reservableCores(workspaceID, daemonID string) (int, int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.hosts[workspaceID][daemonID]
	if st == nil {
		return 0, 0, false
	}
	var load computeHostLoad
	if json.Unmarshal(st.host, &load) != nil {
		return 0, 0, false
	}
	free := load.CPUs - load.JobsCores
	for _, p := range s.placements[workspaceID] {
		if p.daemonID == daemonID {
			free -= max(1, p.cores)
		}
	}
	return free, load.MemAvailable, true
}

// testPeakRSS is the peak RSS a reported job measured, 0 when unknown.
func (s *ComputeStore) testPeakRSS(workspaceID, jobID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.hosts[workspaceID] {
		for _, job := range st.jobs {
			if job.ID != jobID || len(job.Resources) == 0 {
				continue
			}
			var r struct {
				PeakRSSBytes int64 `json:"peak_rss_bytes"`
			}
			if json.Unmarshal(job.Resources, &r) == nil {
				return r.PeakRSSBytes
			}
		}
	}
	return 0
}

// computeGangPlan is a checked gang, ready to queue.
type computeGangPlan struct {
	master  *pendingPlacement
	workers []*pendingPlacement
	gang    computeJobGang
}

type computeGangOwner struct {
	workspaceID, issueID, agentID, agentName, taskID string
}

// planComputeGang checks every host of the gang and builds its placements.
// Nothing is queued: the caller enqueues the plan only when this succeeds.
func (s *ComputeStore) planComputeGang(owner computeGangOwner, master computePlacementCandidate, masterReason string, req computeSubmitRequest, job computePlacementJob, body map[string]any, masterCores int) (*computeGangPlan, error) {
	if len(req.Workers) > computeGangMaxGroups {
		return nil, fmt.Errorf("at most %d --workers groups", computeGangMaxGroups)
	}
	if master.fingerprint == nil || master.fingerprint.Tools["julia"] == "" {
		return nil, fmt.Errorf("master host %s reports no Julia version; gang workers must run the master's exact Julia", master.Hostname)
	}
	julia := master.fingerprint.Tools["julia"]
	require := map[string]string{}
	for k, v := range req.Require {
		require[k] = v
	}
	// Distributed.jl needs the same Julia version on every process.
	require["julia"] = julia

	var workerRSS int64
	if job.Class == "production" && job.FromTest != "" {
		workerRSS = s.testPeakRSS(owner.workspaceID, job.FromTest)
	}
	now := s.now()
	gangID := uuid.NewString()
	masterID := uuid.NewString()
	cookie, err := newComputeGangCookie()
	if err != nil {
		return nil, err
	}
	gang := computeJobGang{ID: gangID, Role: "master", MasterJobID: masterID, MasterHost: master.Hostname,
		Dir: filepath.Join(job.ArtifactRoot, ".multica", "offloads", "gangs", gangID)}

	type need struct {
		cores int
		mem   int64
		label string
	}
	needs := map[string]*need{master.DaemonID: {cores: masterCores, label: master.Hostname}}
	cands := s.candidates(owner.workspaceID)
	var workers []*pendingPlacement
	rejected := map[string]string{}
	for _, wr := range req.Workers {
		host := strings.TrimSpace(wr.Host)
		if host == "" || host == computeHostAuto {
			return nil, fmt.Errorf("--workers needs a named host (auto is not supported for gang workers)")
		}
		if wr.Workers <= 0 || wr.Workers > computeGangMaxWorkers {
			return nil, fmt.Errorf("--workers %s=%d: count must be 1..%d", host, wr.Workers, computeGangMaxWorkers)
		}
		chosen, _, err := selectComputeHost(cands, computePlacementQuery{Host: host, Require: require, WorkDir: job.WorkDir, ArtifactRoot: job.ArtifactRoot})
		if err != nil {
			rejected[host] = err.Error()
			continue
		}
		n := needs[chosen.DaemonID]
		if n == nil {
			n = &need{label: chosen.Hostname}
			needs[chosen.DaemonID] = n
		}
		n.cores += wr.Workers
		if workerRSS > 0 {
			n.mem += int64(math.Ceil(float64(workerRSS*int64(wr.Workers)) * (1 + computeGangMemMargin)))
		}
		workerID := uuid.NewString()
		gang.Members = append(gang.Members, computeGangMember{JobID: workerID, Host: chosen.Hostname, Workers: wr.Workers})
		workers = append(workers, &pendingPlacement{
			placement: ComputePlacement{JobID: workerID, WorkspaceID: owner.workspaceID, OwnerIssueID: owner.issueID, OwnerAgentID: owner.agentID, OwnerAgentName: owner.agentName, OwnerTaskID: owner.taskID,
				Grant:     computePlacementGrant(workerID, owner.taskID, chosen.DaemonID, owner.workspaceID),
				Selection: computePlacementSelection{Requested: host, Require: require, Reason: fmt.Sprintf("gang %s: %d workers on requested host %s", gangID[:8], wr.Workers, host)}, CreatedAt: now.UTC().Format(time.RFC3339Nano)},
			daemonID: chosen.DaemonID, hostname: chosen.Hostname, class: "worker", cores: wr.Workers, createdAt: now,
		})
	}
	if len(rejected) > 0 {
		return nil, &computePlacementError{Message: "gang rejected: not every worker host fits, so nothing was placed", Rejected: rejected}
	}
	for daemonID, n := range needs {
		free, memAvail, ok := s.reservableCores(owner.workspaceID, daemonID)
		switch {
		case !ok:
			rejected[n.label] = "no capacity report"
		case n.cores > free:
			rejected[n.label] = fmt.Sprintf("gang needs %d cores here; %d unreserved", n.cores, max(0, free))
		case n.mem > 0 && n.mem > memAvail:
			rejected[n.label] = fmt.Sprintf("gang needs %s RAM here (test peak RSS × workers + %.0f%%); %s available", formatBytesIEC(n.mem), computeGangMemMargin*100, formatBytesIEC(memAvail))
		}
	}
	if len(rejected) > 0 {
		return nil, &computePlacementError{Message: "gang rejected: admission is all-or-nothing and a host cannot start its part now, so nothing was placed", Rejected: rejected}
	}

	workload := strings.TrimSpace(job.Workload)
	if workload == "" {
		workload = filepath.Base(job.Command[0])
	}
	marshal := func(v map[string]any) (json.RawMessage, error) { return json.Marshal(v) }
	masterGang := gang
	masterBody := cloneJSONMap(body)
	masterBody["gang"] = gangBody(masterGang, cookie)
	raw, err := marshal(masterBody)
	if err != nil {
		return nil, err
	}
	plan := &computeGangPlan{gang: gang}
	plan.master = &pendingPlacement{
		placement: ComputePlacement{JobID: masterID, WorkspaceID: owner.workspaceID, OwnerIssueID: owner.issueID, OwnerAgentID: owner.agentID, OwnerAgentName: owner.agentName, OwnerTaskID: owner.taskID,
			Grant: computePlacementGrant(masterID, owner.taskID, master.DaemonID, owner.workspaceID), Job: raw,
			Selection: computePlacementSelection{Requested: strings.TrimSpace(req.Host), Require: req.Require, SameEnv: req.SameEnv, Reason: "gang master: " + masterReason}, CreatedAt: now.UTC().Format(time.RFC3339Nano)},
		daemonID: master.DaemonID, hostname: master.Hostname, workload: workload, class: job.Class, cores: masterCores, createdAt: now, gang: &masterGang,
	}
	for i, w := range workers {
		g := gang
		g.Role, g.Workers, g.Julia, g.ExeFlags, g.WorkerRSSBytes = "worker", gang.Members[i].Workers, strings.TrimSpace(req.Julia), req.WorkerExeFlags, workerRSS
		wb := cloneJSONMap(body)
		for _, k := range []string{"from_test", "scale", "max_wall_seconds", "outputs"} {
			delete(wb, k)
		}
		wb["class"] = "worker"
		wb["workload"] = workload + "/workers"
		wb["command"] = []string{"julia", "--worker"}
		wb["callback"] = map[string]any{"wake_agent": false, "max_bytes": 4096}
		wb["gang"] = gangBody(g, cookie)
		raw, err := marshal(wb)
		if err != nil {
			return nil, err
		}
		w.placement.Job = raw
		w.workload = workload + "/workers"
		w.gang = &g
		plan.workers = append(plan.workers, w)
	}
	return plan, nil
}

func gangBody(g computeJobGang, cookie string) map[string]any {
	raw, _ := json.Marshal(g)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	out["cookie"] = cookie
	return out
}

func cloneJSONMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// enqueueGang queues every part of a checked gang under one lock, so a
// report in between never sees half a gang.
func (s *ComputeStore) enqueueGang(plan *computeGangPlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := plan.master.placement.WorkspaceID
	s.placements[ws] = append(s.placements[ws], plan.master)
	s.placements[ws] = append(s.placements[ws], plan.workers...)
}

// gangPart is one part of a gang as the store sees it.
type gangPart struct {
	jobID, role, status string
	pending             bool
}

// gangPartsLocked groups the workspace's gang jobs, reported and pending.
func (s *ComputeStore) gangPartsLocked(workspaceID string, now time.Time) map[string][]gangPart {
	gangs := map[string][]gangPart{}
	for _, st := range s.hosts[workspaceID] {
		for _, job := range st.jobs {
			if job.Gang != nil && job.Gang.ID != "" {
				gangs[job.Gang.ID] = append(gangs[job.Gang.ID], gangPart{jobID: job.ID, role: job.Gang.Role, status: job.Status})
			}
		}
	}
	for _, p := range s.placements[workspaceID] {
		if p.gang == nil {
			continue
		}
		status := "queued"
		if now.Sub(p.createdAt) > computePlacementExpireAfter {
			// Nobody picked it up: the gang cannot form.
			status = "failed"
		}
		gangs[p.gang.ID] = append(gangs[p.gang.ID], gangPart{jobID: p.placement.JobID, role: p.gang.Role, status: status, pending: true})
	}
	return gangs
}

func computeJobTerminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "cancelled"
}

// endGangLocked cancels every live part of a gang: reported jobs get a
// cancellation for their daemon's next report, unpicked placements are
// withdrawn.
func (s *ComputeStore) endGangLocked(workspaceID string, parts []gangPart) {
	for _, p := range parts {
		if p.pending {
			list := s.placements[workspaceID]
			for i, pl := range list {
				if pl.placement.JobID == p.jobID {
					s.placements[workspaceID] = append(list[:i:i], list[i+1:]...)
					break
				}
			}
			continue
		}
		if computeJobTerminal(p.status) {
			continue
		}
		if s.cancels[workspaceID] == nil {
			s.cancels[workspaceID] = map[string]bool{}
		}
		s.cancels[workspaceID][p.jobID] = true
	}
}

// cascadeGangsLocked ends every gang whose master has finished (in any
// state) or one of whose worker groups failed or was cancelled. A worker
// group that succeeded early (its master removed the workers) ends nothing.
func (s *ComputeStore) cascadeGangsLocked(workspaceID string, now time.Time) {
	for _, parts := range s.gangPartsLocked(workspaceID, now) {
		over, live := false, false
		for _, p := range parts {
			switch {
			case p.role == "master" && computeJobTerminal(p.status):
				over = true
			case p.role == "worker" && (p.status == "failed" || p.status == "cancelled"):
				over = true
			}
			if !computeJobTerminal(p.status) {
				live = true
			}
		}
		if over && live {
			s.endGangLocked(workspaceID, parts)
		}
	}
}

// cancelGangOfLocked ends the gang the job belongs to, if any.
func (s *ComputeStore) cancelGangOfLocked(workspaceID, gangID string) {
	if gangID == "" {
		return
	}
	if parts := s.gangPartsLocked(workspaceID, s.now())[gangID]; len(parts) > 0 {
		s.endGangLocked(workspaceID, parts)
	}
}
