package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var computeCmd = &cobra.Command{Use: "compute", Short: "Submit and inspect durable daemon-supervised computations"}

var computeSubmitCmd = &cobra.Command{
	Use:   "submit [flags] -- <command> [args...]",
	Short: "Submit a computation that may outlive this agent turn",
	Long: `Submit a computation that may outlive this agent turn.

Two run classes:

  test        (default) Pinned to one CPU with no wall-time cap unless
              --max-wall is set (1s to 6h). The daemon samples the process
              tree (CPU time and utilisation, RSS peak and time series,
              disk read and write bytes and rates, output size) into the
              manifest's "profile".

  production  Must name a successful test run of the same workload
              (--from-test <job-id>) and the scale relative to it (--cores,
              --size-factor, --replicas, --mem-scaling, --time-scaling). The
              daemon predicts peak RAM, cores, disk and wall time and admits
              the run against the host's current workload: it starts now,
              waits in a FIFO queue until it fits, or is rejected when it can
              never fit on this host. The prediction, the admission decision
              and, at the end, predicted vs actual are kept in the manifest
              and the callback.

Progress: the job receives MULTICA_COMPUTE_PROGRESS, a file path, and may
append JSON lines {"done": n, "total": m, "unit": "steps", "message": "..."}.
The daemon derives rate, ETA and a speed trend (steady, slowing, stalled),
shown in the job's status and on the Compute page; it posts no issue notice.
Python:  open(os.environ["MULTICA_COMPUTE_PROGRESS"], "a").write(json.dumps({"done": i, "total": n}) + "\n")
Julia:   open(ENV["MULTICA_COMPUTE_PROGRESS"], "a") do io; println(io, "{\"done\": $i, \"total\": $n}"); end

Callbacks are posted on the issue by the compute-supervisor agent.
Ordinary issue terminal continuations resolve the current authorized issue
assignee at dispatch. The submitting agent and task remain job provenance.

Placement on another host: --host <name> runs the job on that host's daemon,
--host auto on the fitting host with the most free cores. The workdir and
artifact root must then be under the shared root (/mnt/storage), which every
host mounts at the same path; anything else is rejected. The target daemon
copies the workdir (without .git) to its local scratch, runs the job there and
copies back every file the job created or changed, plus its logs
(<artifact-root>/.multica/offloads/<job>.stdout.log) and manifest. A
production run goes to the host of its --from-test run.
--require julia=1.11.3 (repeatable; also isa=x86-64-v3 as a minimum level,
glibc, arch, os) and --same-env (same OS, arch, ISA level, glibc and tool
versions as the submitting host) filter the candidate hosts. The command waits
until the target daemon picks the job up (--place-timeout) and prints it.
Without --host the job runs on this task's own daemon, inside its worktree.

Julia gang (Distributed.jl across hosts): --workers HOST=N (repeatable) makes
the command a gang master and starts N julia workers on each HOST under that
host's daemon. The workers' cores are reserved (not pinned), each worker group
is profiled on its own host as a job of class "worker", and cancelling any
part cancels the whole gang. Admission is all-or-nothing: every host must
have the master's Julia version and enough unreserved cores, or nothing is
placed. The master runs on --host, or on this task's host when --host is
omitted; the workdir must be under /mnt/storage. In the master script:
    using Distributed
    include(ENV["MULTICA_GANG_JL"])
    MulticaGang.addprocs()          # waits for and connects every worker
--worker-exeflags "--project=." passes flags to each worker's julia.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runComputeSubmit,
}

var computeStatusCmd = &cobra.Command{Use: "status <job-id>", Short: "Show a durable computation manifest", Args: cobra.ExactArgs(1), RunE: runComputeStatus}
var computeCancelCmd = &cobra.Command{Use: "cancel <job-id>", Short: "Cancel a durable computation", Args: cobra.ExactArgs(1), RunE: runComputeCancel}

var computeListCmd = &cobra.Command{
	Use:   "list --issue <issue-id>",
	Short: "List durable computations on an issue and its sub-issues",
	Long: `List durable computations whose owner issue is the given issue or any of
its descendants, across every host whose daemon reports to the server.

Each row shows the class, status, progress, ETA and speed trend, current
CPU/RSS, the host, and the owning agent. Any workspace member or agent can
list, so a coordinator can watch the jobs its workers submitted.
Without --issue it lists every job in the workspace.`,
	Args: cobra.NoArgs,
	RunE: runComputeList,
}

func init() {
	computeCmd.GroupID = groupCore
	rootCmd.AddCommand(computeCmd)
	computeCmd.AddCommand(computeSubmitCmd, computeStatusCmd, computeCancelCmd, computeListCmd)
	computeListCmd.Flags().String("issue", "", "Issue id or key; lists jobs on it and its descendants")
	computeListCmd.Flags().Bool("no-descendants", false, "Only jobs owned by the issue itself")
	computeListCmd.Flags().String("output", "table", "Output format: table or json")
	registerComputeSubmitFlags(computeSubmitCmd)
}

func registerComputeSubmitFlags(computeSubmitCmd *cobra.Command) {
	computeSubmitCmd.Flags().String("workload", "", "Stable workload name (defaults to command basename)")
	computeSubmitCmd.Flags().String("workdir", ".", "Working directory in this task or shared .tmp/<task-id> or .tmp/<issue-id> scratch")
	computeSubmitCmd.Flags().String("artifact-root", "", "Artifact root in the same task or scratch root (defaults to workdir)")
	computeSubmitCmd.Flags().StringSlice("env", nil, "Explicit environment entry KEY=VALUE (repeatable)")
	computeSubmitCmd.Flags().String("inputs-json", "{}", "Input identity/provenance JSON")
	computeSubmitCmd.Flags().String("parameters-json", "{}", "Parameter JSON")
	computeSubmitCmd.Flags().StringSlice("seed", nil, "Random seed identity (repeatable)")
	computeSubmitCmd.Flags().StringSlice("output", nil, "Expected output path, relative to artifact root or absolute (repeatable)")
	computeSubmitCmd.Flags().Bool("no-wake-agent", false, "Post the terminal callback without starting a follow-up agent turn")
	computeSubmitCmd.Flags().String("class", "test", "Run class: test (single core, measured) or production (admitted from a test run's profile)")
	computeSubmitCmd.Flags().Duration("max-wall", 0, "Optional wall-time cap for a test run (1s to 6h; omitted means no cap)")
	computeSubmitCmd.Flags().String("from-test", "", "Production only: job id of a successful test run of the same workload")
	computeSubmitCmd.Flags().Int("cores", 0, "Production only: cores the run may use (default: --replicas)")
	computeSubmitCmd.Flags().Float64("size-factor", 1, "Production only: problem size per replica relative to the test")
	computeSubmitCmd.Flags().Int("replicas", 1, "Production only: independent copies of the test workload run concurrently")
	computeSubmitCmd.Flags().String("mem-scaling", "linear", "Production only: how one replica's memory grows with --size-factor (constant|linear)")
	computeSubmitCmd.Flags().String("time-scaling", "linear", "Production only: how one replica's CPU time grows with --size-factor (constant|linear|nlogn|quadratic)")
	computeSubmitCmd.Flags().String("scale-note", "", "Production only: free-text note on the scaling assumption")
	computeSubmitCmd.Flags().String("host", "", "Run on another compute host: its hostname, or auto for the fitting host with the most headroom (workdir must be under /mnt/storage)")
	computeSubmitCmd.Flags().StringSlice("require", nil, "With --host: environment requirement KEY=VERSION, e.g. julia=1.11.3, isa=x86-64-v3 (repeatable)")
	computeSubmitCmd.Flags().Bool("same-env", false, "With --host: only hosts whose OS, arch, ISA level, glibc and tool versions match the submitting host")
	computeSubmitCmd.Flags().Duration("place-timeout", 2*time.Minute, "With --host: how long to wait for the target daemon to pick the job up")
	computeSubmitCmd.Flags().StringSlice("workers", nil, "Julia gang: HOST=N starts N Distributed.jl workers on HOST under its daemon (repeatable); the command is the master")
	computeSubmitCmd.Flags().String("worker-exeflags", "", "Julia gang: flags for each worker's julia, e.g. \"--project=. --startup-file=no\"")
	computeSubmitCmd.Flags().String("julia", "", "Julia gang: julia executable on the worker hosts (default: julia on the daemon's PATH)")
}

func runComputeSubmit(cmd *cobra.Command, args []string) error {
	workdir, _ := cmd.Flags().GetString("workdir")
	absWorkdir, err := filepath.Abs(workdir)
	if err != nil {
		return err
	}
	artifactRoot, _ := cmd.Flags().GetString("artifact-root")
	if artifactRoot != "" {
		artifactRoot, err = filepath.Abs(artifactRoot)
		if err != nil {
			return err
		}
	}
	envArgs, _ := cmd.Flags().GetStringSlice("env")
	env := map[string]string{}
	for _, item := range envArgs {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" || strings.ContainsRune(key, '\x00') {
			return fmt.Errorf("invalid --env %q; expected KEY=VALUE", item)
		}
		env[key] = value
	}
	inputs, _ := cmd.Flags().GetString("inputs-json")
	parameters, _ := cmd.Flags().GetString("parameters-json")
	if !json.Valid([]byte(inputs)) {
		return fmt.Errorf("--inputs-json is not valid JSON")
	}
	if !json.Valid([]byte(parameters)) {
		return fmt.Errorf("--parameters-json is not valid JSON")
	}
	revision, dirty := computeGitProvenance(absWorkdir)
	workload, _ := cmd.Flags().GetString("workload")
	seeds, _ := cmd.Flags().GetStringSlice("seed")
	outputs, _ := cmd.Flags().GetStringSlice("output")
	noWake, _ := cmd.Flags().GetBool("no-wake-agent")
	body := map[string]any{"workload": workload, "command": args, "workdir": absWorkdir, "artifact_root": artifactRoot, "code_revision": revision, "dirty": dirty, "environment": env, "inputs": json.RawMessage(inputs), "parameters": json.RawMessage(parameters), "seeds": seeds, "outputs": outputs, "callback": map[string]any{"wake_agent": !noWake, "max_bytes": 4096}}
	class, _ := cmd.Flags().GetString("class")
	body["class"] = class
	if class == "test" && cmd.Flags().Changed("max-wall") {
		maxWall, _ := cmd.Flags().GetDuration("max-wall")
		if maxWall < time.Second {
			return fmt.Errorf("--max-wall must be at least 1s when supplied")
		}
		body["max_wall_seconds"] = int(maxWall / time.Second)
	}
	fromTest, _ := cmd.Flags().GetString("from-test")
	switch class {
	case "production":
		if fromTest == "" {
			return fmt.Errorf("--class production requires --from-test <job-id> of a successful test run")
		}
		cores, _ := cmd.Flags().GetInt("cores")
		sizeFactor, _ := cmd.Flags().GetFloat64("size-factor")
		replicas, _ := cmd.Flags().GetInt("replicas")
		memScaling, _ := cmd.Flags().GetString("mem-scaling")
		timeScaling, _ := cmd.Flags().GetString("time-scaling")
		note, _ := cmd.Flags().GetString("scale-note")
		body["from_test"] = fromTest
		body["scale"] = map[string]any{"cores": cores, "size_factor": sizeFactor, "replicas": replicas, "mem_scaling": memScaling, "time_scaling": timeScaling, "note": note}
	case "test":
		if fromTest != "" {
			return fmt.Errorf("--from-test applies to --class production only")
		}
	default:
		return fmt.Errorf("unknown --class %q (test|production)", class)
	}
	host, _ := cmd.Flags().GetString("host")
	requireArgs, _ := cmd.Flags().GetStringSlice("require")
	sameEnv, _ := cmd.Flags().GetBool("same-env")
	workers, err := parseComputeWorkers(cmd)
	if err != nil {
		return err
	}
	if strings.TrimSpace(host) == "" && len(workers) == 0 {
		if len(requireArgs) > 0 || sameEnv {
			return fmt.Errorf("--require and --same-env select a host; use them with --host <name>|auto")
		}
		return computeDaemonRequest(cmd.Context(), http.MethodPost, "/offload/submit", body)
	}
	require := map[string]string{}
	for _, item := range requireArgs {
		key, value, ok := strings.Cut(item, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return fmt.Errorf("invalid --require %q; expected KEY=VERSION", item)
		}
		require[key] = value
	}
	timeout, _ := cmd.Flags().GetDuration("place-timeout")
	req := map[string]any{"host": strings.TrimSpace(host), "require": require, "same_env": sameEnv, "job": body}
	if len(workers) > 0 {
		exeflags, _ := cmd.Flags().GetString("worker-exeflags")
		julia, _ := cmd.Flags().GetString("julia")
		req["workers"], req["worker_exeflags"], req["julia"] = workers, strings.Fields(exeflags), strings.TrimSpace(julia)
	}
	return computePlaceRemote(cmd, req, timeout)
}

// parseComputeWorkers reads --workers HOST=N entries.
func parseComputeWorkers(cmd *cobra.Command) ([]map[string]any, error) {
	args, _ := cmd.Flags().GetStringSlice("workers")
	out := make([]map[string]any, 0, len(args))
	for _, item := range args {
		host, count, ok := strings.Cut(item, "=")
		host = strings.TrimSpace(host)
		n, err := strconv.Atoi(strings.TrimSpace(count))
		if !ok || host == "" || err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid --workers %q; expected HOST=N with N > 0", item)
		}
		out = append(out, map[string]any{"host": host, "workers": n})
	}
	if len(out) == 0 && (cmd.Flags().Changed("worker-exeflags") || cmd.Flags().Changed("julia")) {
		return nil, fmt.Errorf("--worker-exeflags and --julia apply to a gang; add --workers HOST=N")
	}
	return out, nil
}

// computePlaceRemote posts a placement to the server, then waits until the
// target daemon reports the job, so the caller learns at once whether it was
// picked up, and why not if it was rejected.
func computePlaceRemote(cmd *cobra.Command, body map[string]any, timeout time.Duration) error {
	if !strings.HasPrefix(strings.TrimSpace(os.Getenv("MULTICA_TOKEN")), "mat_") {
		return fmt.Errorf("--host placement is only available inside an active Multica agent task")
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	var placed struct {
		Job     map[string]any   `json:"job"`
		Host    map[string]any   `json:"host"`
		Workers []map[string]any `json:"workers"`
	}
	err = client.PostJSON(ctx, "/api/compute/jobs", body, &placed)
	cancel()
	if err != nil {
		return fmt.Errorf("place compute job: %w", err)
	}
	jobID, _ := placed.Job["id"].(string)
	hostname, _ := placed.Host["hostname"].(string)
	fmt.Fprintf(os.Stderr, "placed %s on %s; waiting for pickup\n", jobID, hostname)
	for _, w := range placed.Workers {
		wid, _ := w["id"].(string)
		whost, _ := w["hostname"].(string)
		fmt.Fprintf(os.Stderr, "placed worker group %s on %s\n", wid, whost)
	}
	deadline := time.Now().Add(timeout)
	for {
		job, found, err := computeServerJob(cmd.Context(), client, jobID)
		if err == nil && found && !computeJobPending(job) {
			return cli.PrintJSON(os.Stdout, job)
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "%s has not picked %s up within %s; it stays queued on the server and starts when that daemon next reports (a server restart drops it: check `multica compute list`)\n", hostname, jobID, timeout)
			if found {
				return cli.PrintJSON(os.Stdout, job)
			}
			return cli.PrintJSON(os.Stdout, placed.Job)
		}
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func computeJobPending(job map[string]any) bool {
	p, _ := job["placement"].(map[string]any)
	pending, _ := p["pending"].(bool)
	return pending
}

// computeServerJob finds one job in the workspace's compute list.
func computeServerJob(parent context.Context, client *cli.APIClient, jobID string) (map[string]any, bool, error) {
	ctx, cancel := cli.APIContext(parent)
	defer cancel()
	var resp struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if err := client.GetJSON(ctx, "/api/compute", &resp); err != nil {
		return nil, false, err
	}
	for _, job := range resp.Jobs {
		if id, _ := job["id"].(string); id == jobID {
			return job, true, nil
		}
	}
	return nil, false, nil
}

// Status and cancel ask this task's daemon first; a job it does not know ran
// elsewhere (placed with --host), so they fall back to the server, which
// relays the cancellation to the job's daemon.
func runComputeStatus(cmd *cobra.Command, args []string) error {
	err := computeDaemonRequest(cmd.Context(), http.MethodGet, "/offload/"+args[0], nil)
	if !errors.Is(err, errComputeJobNotLocal) {
		return err
	}
	client, cerr := newAPIClient(cmd)
	if cerr != nil {
		return cerr
	}
	job, found, lerr := computeServerJob(cmd.Context(), client, args[0])
	if lerr != nil {
		return fmt.Errorf("look up job on the server: %w", lerr)
	}
	if !found {
		return fmt.Errorf("job %s is not known to this daemon or to any reporting host", args[0])
	}
	return cli.PrintJSON(os.Stdout, job)
}

func runComputeCancel(cmd *cobra.Command, args []string) error {
	err := computeDaemonRequest(cmd.Context(), http.MethodPost, "/offload/"+args[0]+"/cancel", map[string]any{})
	if !errors.Is(err, errComputeJobNotLocal) {
		return err
	}
	client, cerr := newAPIClient(cmd)
	if cerr != nil {
		return cerr
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	var job map[string]any
	if perr := client.PostJSON(ctx, "/api/compute/jobs/"+url.PathEscape(args[0])+"/cancel", map[string]any{}, &job); perr != nil {
		return fmt.Errorf("cancel through the server: %w", perr)
	}
	return cli.PrintJSON(os.Stdout, job)
}

var errComputeJobNotLocal = errors.New("job not known to this daemon")

func computeDaemonRequest(parent context.Context, method, path string, body any) error {
	token := strings.TrimSpace(os.Getenv("MULTICA_TOKEN"))
	if token == "" {
		return fmt.Errorf("MULTICA_TOKEN is required; durable compute submission is only available inside an active Multica task")
	}
	port := 19514
	if raw := strings.TrimSpace(os.Getenv("MULTICA_DAEMON_PORT")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid MULTICA_DAEMON_PORT %q", raw)
		}
		port = n
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("contact local computation supervisor: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound && path != "/offload/submit" {
		return errComputeJobNotLocal
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("computation supervisor returned %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, raw, "", "  ") == nil {
		_, err = fmt.Fprintln(os.Stdout, pretty.String())
		return err
	}
	_, err = os.Stdout.Write(raw)
	return err
}

func computeGitProvenance(workdir string) (string, bool) {
	rev := exec.Command("git", "-C", workdir, "rev-parse", "HEAD")
	raw, err := rev.Output()
	if err != nil {
		return "", false
	}
	status := exec.Command("git", "-C", workdir, "status", "--porcelain")
	dirtyRaw, _ := status.Output()
	return strings.TrimSpace(string(raw)), len(dirtyRaw) > 0
}

type computeListJob struct {
	ID                     string `json:"id"`
	Workload               string `json:"workload"`
	Class                  string `json:"class"`
	Status                 string `json:"status"`
	OwnerIssueID           string `json:"owner_issue_id"`
	OwnerAgentID           string `json:"owner_agent_id"`
	OwnerAgentName         string `json:"owner_agent_name"`
	IssueAssigneeAgentName string `json:"issue_assignee_agent_name"`
	IssueAssigneeAgentID   string `json:"issue_assignee_agent_id"`
	Hostname               string `json:"hostname"`
	CancelPending          bool   `json:"cancel_pending"`
	Progress               *struct {
		Done       float64  `json:"done"`
		Total      float64  `json:"total"`
		Unit       string   `json:"unit"`
		Percent    *float64 `json:"percent"`
		RateShort  float64  `json:"rate_short"`
		ETASeconds *float64 `json:"eta_seconds"`
		Trend      string   `json:"trend"`
	} `json:"progress"`
	Resources *struct {
		CPUUtil      float64 `json:"cpu_util"`
		RSSBytes     int64   `json:"rss_bytes"`
		PeakRSSBytes int64   `json:"peak_rss_bytes"`
	} `json:"resources"`
}

func runComputeList(cmd *cobra.Command, _ []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	query := url.Values{}
	if ref, _ := cmd.Flags().GetString("issue"); ref != "" {
		issue, err := resolveIssueRef(ctx, client, ref)
		if err != nil {
			return fmt.Errorf("resolve issue: %w", err)
		}
		query.Set("issue_id", issue.ID)
		if only, _ := cmd.Flags().GetBool("no-descendants"); only {
			query.Set("descendants", "false")
		}
	}
	path := "/api/compute"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var raw json.RawMessage
	if err := client.GetJSON(ctx, path, &raw); err != nil {
		return fmt.Errorf("list compute jobs: %w", err)
	}
	output, _ := cmd.Flags().GetString("output")
	if output == "json" {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		return cli.PrintJSON(os.Stdout, v)
	}
	var resp struct {
		Jobs []computeListJob `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return err
	}
	headers := []string{"JOB", "WORKLOAD", "CLASS", "STATUS", "PROGRESS", "ETA", "TREND", "CPU", "RSS", "HOST", "SUBMITTER", "ISSUE ASSIGNEE"}
	rows := make([][]string, 0, len(resp.Jobs))
	for _, j := range resp.Jobs {
		progress, eta, trend, cpu, rss, status, agent := j.display()
		id := j.ID
		if len(id) > 8 {
			id = id[:8]
		}
		assignee := j.IssueAssigneeAgentName
		if assignee == "" {
			assignee = j.IssueAssigneeAgentID
		}
		rows = append(rows, []string{id, j.Workload, j.Class, status, progress, eta, trend, cpu, rss, j.Hostname, agent, assignee})
	}
	cli.PrintTable(os.Stdout, headers, rows)
	return nil
}

func (j computeListJob) display() (progress, eta, trend, cpu, rss, status, agent string) {
	progress, eta, trend, cpu, rss = "-", "-", "-", "-", "-"
	if p := j.Progress; p != nil {
		switch {
		case p.Percent != nil:
			progress = fmt.Sprintf("%.0f%%", *p.Percent)
		default:
			progress = fmt.Sprintf("%g %s", p.Done, p.Unit)
		}
		if p.ETASeconds != nil {
			eta = (time.Duration(*p.ETASeconds) * time.Second).Round(time.Second).String()
		}
		if p.Trend != "" {
			trend = p.Trend
		}
	}
	if r := j.Resources; r != nil {
		if j.Status == "running" {
			cpu = fmt.Sprintf("%.0f%%", r.CPUUtil*100)
			rss = computeHumanBytes(r.RSSBytes)
		} else if r.PeakRSSBytes > 0 {
			rss = "peak " + computeHumanBytes(r.PeakRSSBytes)
		}
	}
	status = j.Status
	if j.CancelPending {
		status += " (cancelling)"
	}
	agent = j.OwnerAgentName
	if agent == "" {
		agent = j.OwnerAgentID
	}
	return
}

func computeHumanBytes(n int64) string {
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
