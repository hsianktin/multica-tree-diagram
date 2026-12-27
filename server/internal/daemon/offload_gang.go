package daemon

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Multi-host Julia gang jobs (DEMO1-1186).
//
// A gang is one master job plus one worker group per host, all placed by the
// server in a single submission. The master is an ordinary placed job; its
// script calls MulticaGang.addprocs() from the helper the daemon hands it
// (MULTICA_GANG_JL), which connects Distributed.jl to the workers.
//
// Each worker group is a job of class "worker" on its own host's daemon. The
// daemon launches the group's `julia --worker` processes itself, so they are
// that job's process tree: their cores are reserved in admission (not
// pinned), their CPU, RSS and I/O are profiled on that host, and cancelling
// the job kills them. Once every worker has printed its listening port, the
// launcher writes `<bind-address> <port>` lines to <gang dir>/<job>.endpoints
// on the shared root; the master's helper waits for one such file per group
// and connects to every endpoint with a custom ClusterManager.
//
// Admission is all-or-nothing: the server checks every host before placing
// anything, and a gang part never waits in a daemon's queue — it starts at
// once or fails. The server cancels the rest of the gang when the master
// ends or any worker group fails, so no part outlives the gang.

const (
	offloadClassWorker = "worker"

	gangRoleMaster = "master"
	gangRoleWorker = "worker"

	// gangCookieFile keeps the cluster cookie out of the manifest, which is
	// published under the shared root.
	gangCookieFile = "gang-cookie"
	gangHelperFile = "multica_gang.jl"
	// Julia caps the cookie at 16 bytes (Distributed.HDR_COOKIE_LEN).
	gangCookieLen = 16
	// gangMaxWorkers bounds one group.
	gangMaxWorkers = 256
)

//go:embed offload_gang.jl
var gangHelperSource string

//go:embed offload_gang_worker.sh
var gangWorkerLauncher string

// offloadGangMember is one worker group of a gang.
type offloadGangMember struct {
	JobID   string `json:"job_id"`
	Host    string `json:"host"`
	Workers int    `json:"workers"`
}

// offloadGang is a job's part in a gang.
type offloadGang struct {
	ID          string `json:"id"`
	Role        string `json:"role"`
	MasterJobID string `json:"master_job_id"`
	MasterHost  string `json:"master_host,omitempty"`
	// Dir is the rendezvous directory on the shared root.
	Dir     string              `json:"dir"`
	Members []offloadGangMember `json:"members"`
	// Worker groups only.
	Workers        int      `json:"workers,omitempty"`
	Julia          string   `json:"julia,omitempty"`
	ExeFlags       []string `json:"exeflags,omitempty"`
	WorkerRSSBytes int64    `json:"worker_rss_bytes,omitempty"`
	// Cookie arrives with the placement and is kept in gangCookieFile.
	Cookie string `json:"cookie,omitempty"`
}

// public returns the gang without its cookie, for the manifest and reports.
func (g *offloadGang) public() *offloadGang {
	if g == nil {
		return nil
	}
	out := *g
	out.Cookie = ""
	out.Members = append([]offloadGangMember(nil), g.Members...)
	out.ExeFlags = append([]string(nil), g.ExeFlags...)
	return &out
}

func validGangCookie(c string) bool {
	if len(c) != gangCookieLen {
		return false
	}
	for _, r := range c {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// prepareGang validates a placed job's gang part and, for a worker group,
// builds its command and admission prediction. It runs before the job is
// persisted.
func (m *offloadManager) prepareGang(job *offloadJob, in offloadSubmission, placed *offloadPlacement) error {
	g := in.Gang
	if g == nil {
		if job.Class == offloadClassWorker {
			return errors.New("a worker job must belong to a gang")
		}
		return nil
	}
	if placed == nil {
		return errors.New("gang jobs are placed by the server; submit them with --workers")
	}
	if g.ID == "" || g.MasterJobID == "" {
		return errors.New("gang id and master job id are required")
	}
	if !validGangCookie(g.Cookie) {
		return errors.New("gang cookie must be 16 alphanumeric characters")
	}
	dir := filepath.Clean(g.Dir)
	if !filepath.IsAbs(dir) || !underPath(dir, placed.SharedArtifactRoot) {
		return fmt.Errorf("gang dir %q is not under the shared artifact root", g.Dir)
	}
	if len(g.Members) == 0 {
		return errors.New("a gang needs at least one worker group")
	}
	for _, mem := range g.Members {
		if mem.JobID == "" || mem.Workers <= 0 || mem.Workers > gangMaxWorkers {
			return fmt.Errorf("invalid worker group %+v", mem)
		}
	}
	public := g.public()
	public.Dir = dir
	switch g.Role {
	case gangRoleMaster:
		if job.Class == offloadClassWorker {
			return errors.New("a gang master cannot be a worker job")
		}
		if g.MasterJobID != job.ID {
			return errors.New("gang master job id does not match the job")
		}
	case gangRoleWorker:
		if job.Class != offloadClassWorker {
			return errors.New("a gang worker group must be a worker job")
		}
		if g.Workers <= 0 || g.Workers > gangMaxWorkers {
			return fmt.Errorf("worker count %d out of range (1..%d)", g.Workers, gangMaxWorkers)
		}
		julia := strings.TrimSpace(g.Julia)
		if julia == "" {
			julia = "julia"
		}
		public.Julia = julia
		// The launcher runs `julia <exeflags> --worker=$COOKIE --bind-to <addr>`
		// once per worker, so the workers are this job's process tree.
		job.Command = append([]string{"/bin/bash", "-c", gangWorkerLauncher, "multica-gang-worker", strconv.Itoa(g.Workers), julia}, public.ExeFlags...)
		pred := offloadPrediction{Cores: g.Workers, PeakRSSBytes: int64(float64(g.WorkerRSSBytes*int64(g.Workers)) * 1.25), MemMargin: 0.25,
			Basis: fmt.Sprintf("gang %s: %d Julia workers reserve %d cores", shortID(g.ID), g.Workers, g.Workers)}
		if g.WorkerRSSBytes > 0 {
			pred.Basis += fmt.Sprintf(" and %s each (master's test peak RSS) +25%% margin", formatIEC(g.WorkerRSSBytes))
		}
		job.Prediction = &pred
		job.Progress = "waiting for admission"
	default:
		return fmt.Errorf("unknown gang role %q", g.Role)
	}
	job.Gang = public
	return nil
}

// writeGangCookie stores the cookie beside the job's private state.
func (m *offloadManager) writeGangCookie(id, cookie string) error {
	return os.WriteFile(filepath.Join(m.root, id, gangCookieFile), []byte(cookie), 0o600)
}

func (m *offloadManager) readGangCookie(id string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(m.root, id, gangCookieFile))
	if err != nil {
		return "", err
	}
	c := strings.TrimSpace(string(raw))
	if !validGangCookie(c) {
		return "", errors.New("stored gang cookie is malformed")
	}
	return c, nil
}

// gangEnv returns the environment a gang part runs with.
func (m *offloadManager) gangEnv(id string, g *offloadGang) ([]string, error) {
	cookie, err := m.readGangCookie(id)
	if err != nil {
		return nil, fmt.Errorf("gang cookie: %w", err)
	}
	if err := os.MkdirAll(g.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("create gang dir: %w", err)
	}
	members := make([]string, 0, len(g.Members))
	for _, mem := range g.Members {
		members = append(members, fmt.Sprintf("%s=%d@%s", mem.JobID, mem.Workers, mem.Host))
	}
	env := []string{
		"MULTICA_GANG_ID=" + g.ID,
		"MULTICA_GANG_ROLE=" + g.Role,
		"MULTICA_GANG_DIR=" + g.Dir,
		"MULTICA_GANG_COOKIE=" + cookie,
		"MULTICA_GANG_MEMBERS=" + strings.Join(members, ","),
	}
	switch g.Role {
	case gangRoleMaster:
		helper := filepath.Join(m.root, id, gangHelperFile)
		if err := os.WriteFile(helper, []byte(gangHelperSource), 0o644); err != nil {
			return nil, fmt.Errorf("write gang helper: %w", err)
		}
		env = append(env, "MULTICA_GANG_JL="+helper)
	case gangRoleWorker:
		env = append(env, "MULTICA_GANG_BIND="+gangBindAddress(), "MULTICA_GANG_LABEL="+id)
	}
	return env, nil
}

// gangBindAddress is the address workers listen on and the master dials:
// MULTICA_COMPUTE_GANG_BIND, else this host's Tailscale IPv4 (the hosts are
// not always on one LAN), else its first non-loopback IPv4.
func gangBindAddress() string {
	if v := strings.TrimSpace(os.Getenv("MULTICA_COMPUTE_GANG_BIND")); v != "" {
		return v
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "tailscale", "ip", "-4").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if ip := net.ParseIP(strings.TrimSpace(line)); ip != nil && ip.To4() != nil {
				return ip.String()
			}
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	return "127.0.0.1"
}

// admitGangPart decides a gang part at once: a gang never waits on one host
// while its other parts hold cores elsewhere.
func admitGangNow(adm offloadAdmission) offloadAdmission {
	if adm.Decision == admissionWaiting {
		adm.Decision = admissionRejected
		adm.Reason = "gang parts start together or not at all; this host cannot start it now: " + adm.Reason
	}
	return adm
}

// gangWorkerCallbackWanted reports whether a finished worker group posts its
// own callback: only when it never got to run its workers. A worker group
// that ran ends with its master, whose callback covers the gang.
func gangWorkerCallbackWanted(job *offloadJob) bool {
	if job.Status != "failed" || job.Exit == nil {
		return false
	}
	switch job.Exit.Class {
	case "command_error", "cancelled":
		return false
	}
	return true
}

// gangCallbackLine summarises the gang for its master's callback.
func gangCallbackLine(job *offloadJob) string {
	g := job.Gang
	if g == nil || g.Role != gangRoleMaster {
		return ""
	}
	parts := make([]string, 0, len(g.Members))
	total := 0
	for _, mem := range g.Members {
		total += mem.Workers
		parts = append(parts, fmt.Sprintf("%d on %s (`%s`)", mem.Workers, mem.Host, shortID(mem.JobID)))
	}
	return fmt.Sprintf(" Gang `%s`: %d workers, %s; each worker group's profile is on its own job.", shortID(g.ID), total, strings.Join(parts, ", "))
}
