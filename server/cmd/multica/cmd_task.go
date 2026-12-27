package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Live terminal onto a running agent task (DEMO1-383).
//
// `task attach` follows a run's messages as they arrive and lets the member
// type into it: a line is appended to the agent's session, /stop interrupts
// the turn, /redirect interrupts and continues with a new instruction. Every
// intervention lands in the SAME task and session — the server refuses one
// for a task that is not running, and never enqueues work for it — and each is
// recorded with who sent it and whether the daemon got it in.

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "Watch and intervene in running agent tasks",
}

var taskAttachCmd = &cobra.Command{
	Use:   "attach <task-id>",
	Short: "Open a live terminal onto a running task",
	Long: "A task running in terminal mode (agent custom_env MULTICA_TERMINAL_MODE=1) is attached\n" +
		"to its real terminal: tmux on the daemon host, over `ssh -t <host>` when that is another\n" +
		"machine. Detach with the tmux prefix + d; the run keeps going. --read-only watches only.\n\n" +
		"Any other task gets the message view: print the task's messages so far, then follow new\n" +
		"ones live. Type into it:\n" +
		"  <text>              append a message to the agent's session\n" +
		"  /stop               interrupt the agent (the run ends, the session stays resumable)\n" +
		"  /redirect <text>    interrupt and continue with a new instruction\n" +
		"  /log                show the intervention log\n" +
		"  /quit or Ctrl-D     detach (the run keeps going)\n" +
		"Ctrl-C asks for confirmation; a second Ctrl-C within 3s interrupts the agent.\n" +
		"Exits when the task stops running.",
	Args: exactArgs(1),
	RunE: runTaskAttach,
}

var taskInterveneCmd = &cobra.Command{
	Use:   "intervene <task-id>",
	Short: "Send one intervention to a running task",
	Long: "Send exactly one of --message (append to the session), --stop (interrupt), " +
		"or --redirect (interrupt and continue with a new instruction).",
	Args: exactArgs(1),
	RunE: runTaskIntervene,
}

var taskInterventionsCmd = &cobra.Command{
	Use:   "interventions <task-id>",
	Short: "Show the intervention log of a task",
	Args:  exactArgs(1),
	RunE:  runTaskInterventions,
}

func init() {
	taskCmd.AddCommand(taskAttachCmd)
	taskCmd.AddCommand(taskInterveneCmd)
	taskCmd.AddCommand(taskInterventionsCmd)

	for _, c := range []*cobra.Command{taskAttachCmd, taskInterveneCmd, taskInterventionsCmd} {
		c.Flags().String("issue", "", "Issue ID/key to scope short task ID prefix resolution")
	}
	taskInterveneCmd.Flags().String("message", "", "Append this message to the agent's session")
	taskInterveneCmd.Flags().Bool("stop", false, "Interrupt the agent; the run ends and the session stays resumable")
	taskInterveneCmd.Flags().String("redirect", "", "Interrupt the agent and continue with this instruction")
	taskInterveneCmd.Flags().String("output", "table", "Output format: table or json")
	taskInterventionsCmd.Flags().String("output", "table", "Output format: table or json")
	taskAttachCmd.Flags().Bool("read-only", false, "Watch without typing into the run (tmux attach -r)")
}

// resolveTaskArg resolves a task id argument the way `issue run-messages`
// does: a full UUID, or a short prefix scoped by --issue.
func resolveTaskArg(ctx context.Context, cmd *cobra.Command, client *cli.APIClient, input string) (string, error) {
	issueID := ""
	if issueInput, _ := cmd.Flags().GetString("issue"); issueInput != "" {
		issueRef, err := resolveIssueRef(ctx, client, issueInput)
		if err != nil {
			return "", fmt.Errorf("resolve issue: %w", err)
		}
		issueID = issueRef.ID
	}
	ref, err := resolveTaskRunID(ctx, client, issueID, input)
	if err != nil {
		return "", fmt.Errorf("resolve task run: %w", err)
	}
	return ref.ID, nil
}

// interventionFromFlags maps the intervene flags to (kind, content). Exactly
// one of them must be set.
func interventionFromFlags(message string, stop bool, redirect string) (kind, content string, err error) {
	set := 0
	if message != "" {
		set++
		kind, content = "input", message
	}
	if stop {
		set++
		kind, content = "interrupt", ""
	}
	if redirect != "" {
		set++
		kind, content = "interrupt", redirect
	}
	if set != 1 {
		return "", "", errors.New("pass exactly one of --message, --stop, --redirect")
	}
	return kind, content, nil
}

func postTaskIntervention(ctx context.Context, client *cli.APIClient, taskID, kind, content string) (map[string]any, error) {
	var iv map[string]any
	err := client.PostJSON(ctx, "/api/tasks/"+url.PathEscape(taskID)+"/interventions",
		map[string]any{"kind": kind, "content": content}, &iv)
	return iv, err
}

// taskInterventionLog is the audit list plus the run it belongs to.
type taskInterventionLog struct {
	TaskStatus    string           `json:"task_status"`
	Task          map[string]any   `json:"task"`
	Interventions []map[string]any `json:"interventions"`
}

func getTaskInterventionLog(ctx context.Context, client *cli.APIClient, taskID string) (taskInterventionLog, error) {
	var log taskInterventionLog
	err := client.GetJSON(ctx, "/api/tasks/"+url.PathEscape(taskID)+"/interventions", &log)
	return log, err
}

func runTaskIntervene(cmd *cobra.Command, args []string) error {
	message, _ := cmd.Flags().GetString("message")
	stop, _ := cmd.Flags().GetBool("stop")
	redirect, _ := cmd.Flags().GetString("redirect")
	kind, content, err := interventionFromFlags(message, stop, redirect)
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	taskID, err := resolveTaskArg(ctx, cmd, client, args[0])
	if err != nil {
		return err
	}
	iv, err := postTaskIntervention(ctx, client, taskID, kind, content)
	if err != nil {
		return fmt.Errorf("send intervention: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, iv)
	}
	fmt.Fprintf(os.Stdout, "Intervention %s (%s) recorded as %s; the daemon applies it within a few seconds.\n",
		strVal(iv, "id"), describeIntervention(iv), strVal(iv, "status"))
	return nil
}

func runTaskInterventions(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	taskID, err := resolveTaskArg(ctx, cmd, client, args[0])
	if err != nil {
		return err
	}
	log, err := getTaskInterventionLog(ctx, client, taskID)
	if err != nil {
		return fmt.Errorf("list interventions: %w", err)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		return cli.PrintJSON(os.Stdout, log)
	}
	printInterventionTable(os.Stdout, log.Interventions)
	return nil
}

func printInterventionTable(w io.Writer, ivs []map[string]any) {
	headers := []string{"CREATED", "ACTOR", "KIND", "STATUS", "CONTENT", "ERROR"}
	rows := make([][]string, 0, len(ivs))
	for _, iv := range ivs {
		created := strVal(iv, "created_at")
		if len(created) >= 19 {
			created = created[:19]
		}
		rows = append(rows, []string{
			created,
			strVal(iv, "actor_type") + ":" + shortID(strVal(iv, "actor_id")),
			describeIntervention(iv),
			strVal(iv, "status"),
			truncateRunes(strVal(iv, "content"), 50),
			truncateRunes(strVal(iv, "error"), 40),
		})
	}
	cli.PrintTable(w, headers, rows)
}

// describeIntervention names what an intervention does: input, stop, or
// redirect.
func describeIntervention(iv map[string]any) string {
	if strVal(iv, "kind") != "interrupt" {
		return "input"
	}
	if strVal(iv, "content") == "" {
		return "stop"
	}
	return "redirect"
}

// ---------------------------------------------------------------------------
// attach
// ---------------------------------------------------------------------------

// attachAction is one line typed into the attached terminal.
type attachAction struct {
	kind    string // "input" or "interrupt"; empty for local commands
	content string
	quit    bool
	log     bool
	help    bool
}

// parseAttachLine interprets a line typed into `task attach`. ok is false
// for a blank line.
func parseAttachLine(line string) (action attachAction, ok bool, err error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return attachAction{}, false, nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		return attachAction{kind: "input", content: trimmed}, true, nil
	}
	name, rest, _ := strings.Cut(trimmed, " ")
	rest = strings.TrimSpace(rest)
	switch name {
	case "/quit", "/exit", "/detach":
		return attachAction{quit: true}, true, nil
	case "/log":
		return attachAction{log: true}, true, nil
	case "/help":
		return attachAction{help: true}, true, nil
	case "/stop":
		return attachAction{kind: "interrupt"}, true, nil
	case "/redirect":
		if rest == "" {
			return attachAction{}, false, errors.New("usage: /redirect <instruction>")
		}
		return attachAction{kind: "interrupt", content: rest}, true, nil
	default:
		return attachAction{}, false, fmt.Errorf("unknown command %s (try /help)", name)
	}
}

const attachHelp = "Type a line to send it to the agent. /stop interrupts, /redirect <text> interrupts and redirects,\n" +
	"/log shows interventions, /quit detaches (the run keeps going)."

// renderTaskMessage renders one run message compactly for the terminal. An
// empty string means the message is not shown.
func renderTaskMessage(m map[string]any) string {
	switch strVal(m, "type") {
	case "text":
		return strings.TrimRight(strVal(m, "content"), "\n")
	case "thinking":
		return ""
	case "tool_use":
		input, _ := m["input"].(map[string]any)
		return fmt.Sprintf("▶ %s(%s)", strVal(m, "tool"), summarizeToolArgs(input))
	case "tool_result":
		out := strVal(m, "output")
		if out == "" {
			out = strVal(m, "content")
		}
		first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
		return "  ↳ " + truncateRunes(first, 120)
	case "error":
		return "✖ " + strVal(m, "content")
	default:
		if c := strVal(m, "content"); c != "" {
			return fmt.Sprintf("[%s] %s", strVal(m, "type"), c)
		}
		return ""
	}
}

// summarizeToolArgs picks the argument a reader recognises a tool call by,
// falling back to compact JSON.
func summarizeToolArgs(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	for _, key := range []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt"} {
		if v, ok := input[key].(string); ok && v != "" {
			first, _, _ := strings.Cut(v, "\n")
			return truncateRunes(first, 80)
		}
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make(map[string]any, len(keys))
	for _, k := range keys {
		ordered[k] = input[k]
	}
	data, _ := json.Marshal(ordered)
	return truncateRunes(string(data), 80)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func renderInterventionStatus(iv map[string]any) string {
	line := fmt.Sprintf("· intervention %s (%s): %s", shortID(strVal(iv, "id")), describeIntervention(iv), strVal(iv, "status"))
	if e := strVal(iv, "error"); e != "" {
		line += " — " + e
	}
	return line
}

func attachHeader(taskID string, task map[string]any) string {
	issue := strVal(task, "issue_identifier")
	if issue == "" {
		issue = "-"
	}
	agentName := strVal(task, "agent_name")
	if agentName == "" {
		agentName = strVal(task, "agent_id")
	}
	session := strVal(task, "session_id")
	if session == "" {
		session = "-"
	}
	return fmt.Sprintf("── task %s · issue %s · agent %s · session %s · %s ──",
		taskID, issue, agentName, session, strVal(task, "status"))
}

func runTaskAttach(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	taskID, err := resolveTaskArg(ctx, cmd, client, args[0])
	cancel()
	if err != nil {
		return err
	}
	readOnly, _ := cmd.Flags().GetBool("read-only")
	ctx, cancel = cli.APIContext(context.Background())
	log, err := getTaskInterventionLog(ctx, client, taskID)
	cancel()
	if err != nil {
		return fmt.Errorf("load task: %w", err)
	}
	if term, ok := runningTerminal(log); ok {
		host, _ := os.Hostname()
		return attachTerminal(context.Background(), client, taskID, term, readOnly, host, os.Stdout, runInteractive)
	}
	if readOnly {
		// Ctrl-C keeps its default meaning here: leave.
		return attachTask(context.Background(), client, taskID, nil, os.Stdout, nil, time.Second)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	return attachTask(context.Background(), client, taskID, os.Stdin, os.Stdout, sigCh, time.Second)
}

// taskTerminal is where a terminal-mode run's tmux session lives, as the
// daemon reported it (DEMO1-383 phase 2).
type taskTerminal struct {
	Socket  string `json:"socket"`
	Session string `json:"session"`
	Host    string `json:"host"`
}

// terminalNamePattern matches what the server accepts for each field; the
// values go on a tmux and ssh command line, so anything else is refused here
// too rather than trusted.
var terminalNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// runningTerminal returns the task's terminal when the task is running in
// terminal mode.
func runningTerminal(log taskInterventionLog) (taskTerminal, bool) {
	raw, ok := log.Task["terminal"].(map[string]any)
	if !ok || log.TaskStatus != "running" {
		return taskTerminal{}, false
	}
	term := taskTerminal{Socket: strVal(raw, "socket"), Session: strVal(raw, "session"), Host: strVal(raw, "host")}
	for _, v := range []string{term.Socket, term.Session, term.Host} {
		if !terminalNamePattern.MatchString(v) {
			return taskTerminal{}, false
		}
	}
	return term, true
}

// sameHost compares host names ignoring case and any domain suffix.
func sameHost(a, b string) bool {
	short := func(h string) string {
		h = strings.ToLower(strings.TrimSpace(h))
		if i := strings.IndexByte(h, '.'); i > 0 {
			h = h[:i]
		}
		return h
	}
	return a != "" && short(a) == short(b)
}

// terminalAttachArgv is the command that attaches to term from localHost:
// tmux directly on the daemon host, else through `ssh -t`.
func terminalAttachArgv(term taskTerminal, readOnly bool, localHost string) []string {
	argv := []string{"tmux", "-L", term.Socket, "attach-session", "-t", "=" + term.Session}
	if readOnly {
		argv = append(argv, "-r")
	}
	if sameHost(term.Host, localHost) {
		return argv
	}
	return append([]string{"ssh", "-t", "--", term.Host}, argv...)
}

// runInteractive runs argv on the user's terminal and waits for it.
func runInteractive(argv []string) error {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("%s not found: %w", argv[0], err)
	}
	c := exec.Command(path, argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	// tmux owns the terminal while attached; a Ctrl-C reaching this process
	// would kill it before the detach is recorded.
	signal.Ignore(os.Interrupt)
	defer signal.Reset(os.Interrupt)
	return c.Run()
}

// attachTerminal attaches to a terminal-mode run's real terminal and records
// the attach and the detach in the task's intervention log.
func attachTerminal(ctx context.Context, client *cli.APIClient, taskID string, term taskTerminal, readOnly bool, localHost string, out io.Writer, run func([]string) error) error {
	mode := ""
	if readOnly {
		mode = "read-only"
	}
	reqCtx, cancel := cli.APIContext(ctx)
	_, err := postTaskIntervention(reqCtx, client, taskID, "attach", mode)
	cancel()
	if err != nil {
		return fmt.Errorf("record attach: %w", err)
	}
	argv := terminalAttachArgv(term, readOnly, localHost)
	fmt.Fprintf(out, "── attaching to task %s terminal on %s (%s); detach with the tmux prefix + d ──\n", taskID, term.Host, strings.Join(argv, " "))
	runErr := run(argv)
	reqCtx, cancel = cli.APIContext(ctx)
	_, detachErr := postTaskIntervention(reqCtx, client, taskID, "detach", mode)
	cancel()
	if runErr != nil {
		return fmt.Errorf("attach to terminal: %w (the run may have ended; `multica task interventions %s` shows its log)", runErr, taskID)
	}
	if detachErr != nil {
		fmt.Fprintf(out, "✖ detach not recorded: %v\n", detachErr)
	}
	fmt.Fprintln(out, "── detached; the run keeps going ──")
	return nil
}

// attachTask is the attach loop, with its terminal and signals injectable for
// tests. One goroutine does all printing, so output never interleaves.
func attachTask(ctx context.Context, client *cli.APIClient, taskID string, in io.Reader, out io.Writer, sigCh <-chan os.Signal, poll time.Duration) error {
	call := func(fn func(context.Context) error) error {
		reqCtx, cancel := cli.APIContext(ctx)
		defer cancel()
		return fn(reqCtx)
	}

	var log taskInterventionLog
	if err := call(func(c context.Context) (err error) { log, err = getTaskInterventionLog(c, client, taskID); return }); err != nil {
		return fmt.Errorf("load task: %w", err)
	}
	fmt.Fprintln(out, attachHeader(taskID, log.Task))

	seen := map[string]string{} // intervention id -> last printed status
	for _, iv := range log.Interventions {
		seen[strVal(iv, "id")] = strVal(iv, "status")
	}
	lastSeq := 0
	printMessages := func() error {
		path := "/api/tasks/" + url.PathEscape(taskID) + "/messages"
		if lastSeq > 0 {
			path += fmt.Sprintf("?since=%d", lastSeq)
		}
		var msgs []map[string]any
		if err := call(func(c context.Context) error { return client.GetJSON(c, path, &msgs) }); err != nil {
			return err
		}
		for _, m := range msgs {
			if seq, ok := m["seq"].(float64); ok && int(seq) > lastSeq {
				lastSeq = int(seq)
			}
			if line := renderTaskMessage(m); line != "" {
				fmt.Fprintln(out, line)
			}
		}
		return nil
	}
	printInterventionChanges := func(ivs []map[string]any) {
		for _, iv := range ivs {
			id, status := strVal(iv, "id"), strVal(iv, "status")
			if seen[id] != status {
				seen[id] = status
				fmt.Fprintln(out, renderInterventionStatus(iv))
			}
		}
	}

	if err := printMessages(); err != nil {
		return fmt.Errorf("load messages: %w", err)
	}
	if log.TaskStatus != "running" {
		fmt.Fprintf(out, "── task is %s; nothing to attach to ──\n", log.TaskStatus)
		return nil
	}
	// A nil in is the read-only view: nothing is read, so nothing is sent.
	var lines chan string
	if in == nil {
		fmt.Fprintln(out, "── attached read-only; Ctrl-C to detach ──")
	} else {
		fmt.Fprintln(out, "── attached. "+attachHelp+" ──")
		lines = make(chan string)
		go func() {
			defer close(lines)
			scanner := bufio.NewScanner(in)
			scanner.Buffer(make([]byte, 64*1024), 1024*1024)
			for scanner.Scan() {
				lines <- scanner.Text()
			}
		}()
	}

	send := func(kind, content string) {
		var iv map[string]any
		err := call(func(c context.Context) (err error) {
			iv, err = postTaskIntervention(c, client, taskID, kind, content)
			return
		})
		if err != nil {
			fmt.Fprintf(out, "✖ intervention not sent: %v\n", err)
			return
		}
		seen[strVal(iv, "id")] = strVal(iv, "status")
		fmt.Fprintln(out, renderInterventionStatus(iv))
	}

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	var ctrlCAt time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-sigCh:
			if !ctrlCAt.IsZero() && time.Since(ctrlCAt) <= 3*time.Second {
				ctrlCAt = time.Time{}
				send("interrupt", "")
				continue
			}
			ctrlCAt = time.Now()
			fmt.Fprintln(out, "· press Ctrl-C again within 3s to interrupt the agent, /quit to detach")
		case line, ok := <-lines:
			if !ok {
				fmt.Fprintln(out, "── detached; the run keeps going ──")
				return nil
			}
			action, ok, err := parseAttachLine(line)
			switch {
			case err != nil:
				fmt.Fprintln(out, "✖ "+err.Error())
			case !ok:
			case action.quit:
				fmt.Fprintln(out, "── detached; the run keeps going ──")
				return nil
			case action.help:
				fmt.Fprintln(out, attachHelp)
			case action.log:
				var cur taskInterventionLog
				if err := call(func(c context.Context) (err error) { cur, err = getTaskInterventionLog(c, client, taskID); return }); err != nil {
					fmt.Fprintf(out, "✖ load intervention log: %v\n", err)
				} else {
					printInterventionTable(out, cur.Interventions)
				}
			default:
				send(action.kind, action.content)
			}
		case <-ticker.C:
			// Messages first, then the run state: a run that just ended has
			// its last messages flushed before the final status line.
			if err := printMessages(); err != nil {
				if taskGone(err) {
					fmt.Fprintf(out, "── task is no longer available (%v); detached ──\n", err)
					return nil
				}
				continue // transient; next tick retries
			}
			var cur taskInterventionLog
			if err := call(func(c context.Context) (err error) { cur, err = getTaskInterventionLog(c, client, taskID); return }); err != nil {
				if taskGone(err) {
					fmt.Fprintf(out, "── task is no longer available (%v); detached ──\n", err)
					return nil
				}
				continue
			}
			printInterventionChanges(cur.Interventions)
			if cur.TaskStatus != "running" {
				_ = printMessages()
				fmt.Fprintf(out, "── task %s ──\n", cur.TaskStatus)
				return nil
			}
		}
	}
}

// taskGone reports a poll error that will not heal on retry: the task was
// deleted (404) or the caller lost access to it (403). Anything else — a
// network blip, a 5xx — is retried on the next tick.
func taskGone(err error) bool {
	var httpErr *cli.HTTPError
	return errors.As(err, &httpErr) &&
		(httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusForbidden)
}
