package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// The eight atomic run states ISS-13 accounts for. Four are non-executing
// overhead — waiting on an API key, on the model's first byte, on a scheduler
// slot, or on a background subtask — and four are effective execution: thinking,
// generating, running a local command, or any other tool call. The swimlane view
// stacks exactly these, so the daemon classifies every observed interval into one
// of them and never invents a ninth.
const (
	spanQueueKey     = "queue_key"
	spanWaitReply    = "wait_reply"
	spanPendingSched = "pending_sched"
	spanWaitBG       = "wait_bg"
	spanThinking     = "thinking"
	spanGenerating   = "generating"
	spanExecCmd      = "exec_cmd"
	spanTool         = "tool"
)

// spanStateOrder is the spec's order (waiting states first, then execution),
// used to make log lines and API summaries stable.
var spanStateOrder = []string{
	spanQueueKey, spanWaitReply, spanPendingSched, spanWaitBG,
	spanThinking, spanGenerating, spanExecCmd, spanTool,
}

// execCmdTools are provider tool names that run a local command or script. They
// are their own state (`exec_cmd`) because a build, test run or install is the
// interval an operator most wants separated from generic tool plumbing. Names are
// matched case-insensitively: providers capitalise them differently
// (Claude's `Bash` vs Codex's `exec_command`).
var execCmdTools = map[string]struct{}{
	"bash":             {},
	"shell":            {},
	"sh":               {},
	"zsh":              {},
	"exec_command":     {},
	"shell_command":    {},
	"run_command":      {},
	"run_terminal_cmd": {},
	"terminal":         {},
	"local_shell":      {},
	"powershell":       {},
	"cmd":              {},
	"execute_command":  {},
}

// backgroundTools are calls whose result is a handle rather than the work: the
// provider returns a background-shell id and the body of the run continues
// elsewhere. The interval from that result to the model's next output is waiting
// on a background subtask (`wait_bg`), which is exactly the blockage REQ-502
// needs to surface.
var backgroundTools = map[string]struct{}{
	"bashoutput":            {},
	"bash_output":           {},
	"wait_for_background":   {},
	"waitforbackgroundtask": {},
	"async_wait":            {},
}

// IsExecCommandTool reports whether a provider tool name runs a local command.
func IsExecCommandTool(tool string) bool {
	_, ok := execCmdTools[strings.ToLower(strings.TrimSpace(tool))]
	return ok
}

// IsBackgroundTool reports whether a tool hands back a background handle. The
// daemon cannot see a provider's async bookkeeping, so this is name-based and
// deliberately small: only names whose contract is "returned a handle, the work
// continues after the call" qualify.
func IsBackgroundTool(tool string) bool {
	_, ok := backgroundTools[strings.ToLower(strings.TrimSpace(tool))]
	return ok
}

// telemetrySpan is one interval in the shape the server stores.
//
// Token fields: input_tokens and cached_input_tokens are the provider's own
// figures for the prompt (fresh evaluation vs. prefix-cache read); output_tokens
// is generated output; inference_tokens is the prompt size the model was invoked
// with, so a client can compute the cache hit rate as
// cached_input_tokens / inference_tokens without knowing the provider.
type telemetrySpan struct {
	StateKind         string
	ToolName          string
	CallID            string
	StartedAt         time.Time
	EndedAt           time.Time
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	InferenceTokens   int64
	// TokenSource says where the token figures came from: "provider" when the
	// model's own request reported them, "apportioned" when they were split out
	// of a run total. Empty when the interval carries no tokens. A consumer that
	// bills or reports a cache hit rate must show which of the two it is looking
	// at, because only the first is a measurement.
	TokenSource string
	// Overlap marks a row that carries a parallel call's TRUE lifetime but not
	// the run's exclusive wall clock: the call overlapped another, so the lane
	// row for this call covers only the part it was the blocked-on call. A
	// consumer summing whole-run wall clock skips these rows; a per-call view
	// reads them (and falls back to the lane row when none exists).
	Overlap bool
}

func (s telemetrySpan) duration() time.Duration {
	if s.EndedAt.Before(s.StartedAt) {
		return 0
	}
	return s.EndedAt.Sub(s.StartedAt)
}

func (s telemetrySpan) durationMs() int64 {
	return s.duration().Milliseconds()
}

// runTelemetry converts an observed provider message stream into the eight
// states. It holds no clocks, network or goroutines: the caller feeds it messages
// with the instant they were observed, so the classification is exactly
// reproducible in a test.
//
// The invariant is that the spans of a run tile its whole observed wall clock:
// every instant from the first accounted instant to finish() belongs to exactly
// one span, and no two spans overlap. Where the message stream cannot say what
// the run was doing (a silence the daemon did not classify when it closed an
// interval), finish() fills the hole rather than leaving a gap — see closeGaps.
//
// Transitions, in the order a drain loop sees them:
//
//   - tool_use        -> tool or exec_cmd, keyed by call id, and left open until
//     its OWN result. Providers issue calls in parallel; each call
//     owns its true start and end, and results may arrive in any
//     order.
//   - tool_result     -> closes THE CALL IT NAMES, not whichever call is open.
//     Tool results can arrive out of order, and a
//     result for a different call must not be credited to the
//     open one (that is how a 1 s command was recorded as 5 s).
//   - thinking        -> thinking.
//   - text/error      -> generating.
//
// Because calls overlap, the stackable wall clock and the per-call lifetimes are
// two different questions, answered by two kinds of row:
//
//   - the EXCLUSIVE LANE (Overlap false) tiles the run: exactly one call owns it
//     at a time — the one the run is blocked on — so its rows sum to wall clock;
//   - a PARALLEL row (Overlap true) carries a call's real start-to-result
//     interval when another call overlapped it. It is never summed into the
//     lane, and a reader that wants "how long did this Read take" uses it.
//
// An interval that never receives its closing message is closed when the run
// ends, so no observed wall clock is lost.
type runTelemetry struct {
	startedAt time.Time

	// Open interval. state == "" means nothing is open.
	state      string
	stateStart time.Time

	// Calls. Providers issue tool calls in parallel and report their results in
	// any order, so a single "open call" cannot represent a run: closing the
	// open one at the next call's start recorded a 2 s read as 1 s (ISS-13
	// review). Every call is therefore tracked by its own id until ITS result
	// arrives, and keeps its true start and end regardless of what else starts
	// or finishes in between.
	//
	// The wall-clock lane is separate. The swimlane stacks per-state durations,
	// so counting two overlapping calls in full would double the run's clock.
	// Exactly one call owns the exclusive lane at a time (`laneOwner`); when it
	// finishes, the lane passes to the earliest call still outstanding. A call
	// whose lane interval was truncated by overlap gets an extra, non-exclusive
	// row carrying its true lifetime (see callLifetimes), so both facts are
	// stored and neither is summed into the other.
	outstanding map[string]*openToolCall
	laneOwner   string
	laneStart   time.Time
	// laneCallID / laneToolName are the identity stamped on the open tool
	// interval. The lane is the run's exclusive clock, so exactly one call names
	// it at a time and its row carries that call's id.
	laneCallID   string
	laneToolName string
	nextAnon     int
	// calls is every call in start order, closed or not, so callLifetimes can
	// emit the true interval of a call that never owned the lane.
	calls []*openToolCall

	// closedCalls remembers call ids whose interval already ended, so a late or
	// duplicate result for one is recognised and ignored instead of being
	// credited to whichever call happens to be open now. Bounded because a run
	// issues finitely many calls.
	closedCalls map[string]struct{}

	// background is the last tool known to hand back a handle, consumed by the
	// next model-produced message — the evidence the run stopped waiting on it.
	background *backgroundCall

	// producedOutput records that the run has already emitted model output, so a
	// gap that ends in a tool call is the model deciding what to do next rather
	// than the run waiting for its first byte.
	producedOutput bool

	// lastEventAt is the instant of the most recent classified message. It is the
	// lower edge of any gap left when an interval closes without a successor, and
	// the upper edge of the trailing gap finish() fills.
	lastEventAt time.Time

	// hasRequest marks that a provider reported a figure for one request (the
	// exact case), and hasTurn that it reported a figure for a whole turn (a
	// measurement at turn granularity, distributed within the turn). A run total
	// falls back to apportionment only when neither exists.
	hasRequest bool
	hasTurn    bool

	// turnUsage is the last cumulative per-turn usage a backend reported, used
	// to diff a running total into per-request deltas.
	turnUsage    map[string]agent.TokenUsage
	turnUsageSet bool

	// turnWindows holds the per-turn figures a backend reported, each covering
	// the stretch since its previous report. They are distributed at finish()
	// over the model intervals they cover, so a turn with several invocations is
	// never presented as one request's measured usage.
	turnWindows []turnWindow
	lastTurnAt  time.Time

	// Credits held for the currently open interval, consumed when it closes.
	openInputTokens  int64
	openOutputTokens int64
	openCachedTokens int64
	openTokenSource  string

	// pendingUsage holds per-request usage that arrived when no model interval
	// was open; finish() attributes it rather than dropping it.
	pendingUsage []pendingUsage

	// runTotal is the run-level fallback, apportioned at finish() only when no
	// per-request figure was ever seen.
	runTotal *agent.TokenUsage

	spans []telemetrySpan
}

type pendingUsage struct {
	at     time.Time
	usage  agent.TokenUsage
	source string
}

// turnWindow is one turn-scoped token figure and the stretch of run it covers.
type turnWindow struct {
	from  time.Time
	to    time.Time
	usage agent.TokenUsage
}

type openToolCall struct {
	// key is the tracker's identity for the call: the provider's call id when
	// it sent one, otherwise a synthetic key so an id-less call can still be
	// tracked and closed. It is never persisted.
	key    string
	callID string
	tool   string
	isExec bool
	start  time.Time
	// end is the instant the call's own result arrived (or the run's end for a
	// call that never got one). It is the call's true lifetime end, which may
	// lie after another call has already started.
	end    time.Time
	laneMs int64 // the part of the lifetime that owned the exclusive lane
}

type backgroundCall struct {
	tool string
	at   time.Time
}

// newRunTelemetry starts a tracker at startedAt, pre-seeded with intervals that
// happened before the tracker existed (the queue and handoff waits).
func newRunTelemetry(startedAt time.Time, pre ...telemetrySpan) *runTelemetry {
	sorted := make([]telemetrySpan, 0, len(pre))
	for _, span := range pre {
		if !span.EndedAt.IsZero() && !span.EndedAt.Before(span.StartedAt) {
			sorted = append(sorted, span)
		}
	}
	run := &runTelemetry{
		startedAt:   startedAt,
		spans:       sorted,
		closedCalls: map[string]struct{}{},
		outstanding: map[string]*openToolCall{},
	}
	// An interval is open from the first instant the tracker owns. Between the
	// claim and the agent's first message the daemon is preparing the execution
	// environment, which is a scheduling wait — not model latency — so the run
	// starts as pending_sched rather than with a hole. The start is pushed past
	// any pre-run span already seeded, so the two cannot overlap and the run
	// tiles from the earliest accounted instant.
	start := startedAt
	for _, span := range sorted {
		if span.EndedAt.After(start) {
			start = span.EndedAt
		}
	}
	run.state = spanPendingSched
	run.stateStart = start
	run.lastEventAt = start
	return run
}

// startState opens state at t, closing whatever is open. Re-entering the state
// already open extends it instead of producing two adjacent rows.
// startState opens state at t, closing whatever is open. Re-entering the state
// already open extends it instead of producing two adjacent rows.
func (r *runTelemetry) startState(state string, t time.Time) {
	if r.state == state {
		return
	}
	r.closeState(t)
	r.state = state
	r.stateStart = t
}

func (r *runTelemetry) closeState(t time.Time) {
	if r.state == "" {
		return
	}
	if t.Before(r.stateStart) {
		t = r.stateStart
	}
	span := telemetrySpan{
		StateKind: r.state,
		ToolName:  r.laneToolName,
		CallID:    r.laneCallID,
		StartedAt: r.stateStart,
		EndedAt:   t,
	}
	// Only a model interval carries tokens; a wait or a tool interval has a
	// provider cost of zero for these purposes.
	if r.state == spanGenerating || r.state == spanThinking {
		span.InputTokens = r.openInputTokens
		span.OutputTokens = r.openOutputTokens
		span.CachedInputTokens = r.openCachedTokens
		span.InferenceTokens = r.openInputTokens + r.openCachedTokens
		span.TokenSource = r.openTokenSource
	}
	r.spans = append(r.spans, span)
	r.openInputTokens, r.openOutputTokens, r.openCachedTokens = 0, 0, 0
	r.openTokenSource = ""
	r.laneCallID, r.laneToolName = "", ""
	r.state = ""
	r.stateStart = time.Time{}
}

// noteEvent records that a message arrived at t. It is the anchor closeGaps uses
// so a filled hole never extends past data the daemon actually observed.
func (r *runTelemetry) noteEvent(t time.Time) {
	if t.After(r.lastEventAt) {
		r.lastEventAt = t
	}
}

// isUsageOnly reports a message that exists only to carry a token figure. It
// must not move the state machine: a turn's usage is reported after that turn's
// output, and treating the report as an event would close the generating
// interval at the wrong instant and open a spurious wait.
func isUsageOnly(msg agent.Message) bool {
	return msg.Type == agent.MessageStatus && msg.Status == "usage"
}

// observe processes one provider message observed at t.
func (r *runTelemetry) observe(msg agent.Message, t time.Time) {
	if isUsageOnly(msg) {
		if msg.Usage != nil {
			r.absorbUsage(msg, t)
		}
		return
	}
	// The state transition comes first: a message carrying usage is the output of
	// the request that usage describes, so the interval it opens is the interval
	// the tokens belong to. Crediting before the transition would charge them to
	// whatever the run was waiting on instead.
	switch msg.Type {
	case agent.MessageText, agent.MessageError:
		// Model output: whatever the run was waiting for is over, including a
		// background subtask it had handed off.
		r.background = nil
		r.producedOutput = true
		r.noteEvent(t)
		r.startState(spanGenerating, t)
	case agent.MessageThinking:
		r.background = nil
		r.producedOutput = true
		r.noteEvent(t)
		r.startState(spanThinking, t)
	case agent.MessageToolUse:
		r.background = nil
		r.noteEvent(t)
		r.openTool(msg, t)
	case agent.MessageToolResult:
		if !r.closeToolCall(msg, t) {
			// An unmatched result is not a pending call finishing, so it says
			// nothing about which interval the run is in. Accounting for it as a
			// transition would let one call's result truncate another's command.
			return
		}
		r.noteEvent(t)
	case agent.MessageStatus:
		// A status message carries a session pointer, not progress. The agent
		// process is now up and the run's next observable step is the model's
		// first byte, so from here the wait is wait_reply rather than the
		// environment-prep scheduling it replaces. A status that arrives while
		// the run is already working (generating, or a tool in flight) is
		// bookkeeping and moves nothing.
		if !r.producedOutput && len(r.outstanding) == 0 {
			r.startState(spanWaitReply, t)
			r.lastEventAt = laterOf(r.lastEventAt, t)
		}
	}
	if msg.Usage != nil {
		r.absorbUsage(msg, t)
	}
}

// absorbUsage records a message's provider-reported token figure.
//
// A request-scoped figure (the default, UsageScope empty or "request") is what
// this one model invocation spent, and is credited to the interval it closes.
// A turn-scoped figure is a measurement of the whole turn — several invocations
// and the tool calls between them — so it cannot be attached to one interval
// without pretending the other invocations were free. It is held as a turn
// window and spread over the model intervals it covers at finish(), labelled
// with its own turn granularity.
func (r *runTelemetry) absorbUsage(msg agent.Message, t time.Time) {
	u := *msg.Usage
	if msg.UsageScope == agent.UsageScopeTurnDelta {
		// The backend already diffed this turn: the figure is what the turn's
		// invocations spent in total, measured by the provider. It is held as a
		// turn window and split over the model intervals it covers at finish,
		// labelled `provider_turn` — exact in total, not attributable to one
		// request.
		r.turnUsageSet = true
		if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 {
			return
		}
		from := r.lastTurnAt
		if from.IsZero() {
			from = r.startedAt
		}
		r.lastTurnAt = t
		r.hasTurn = true
		r.turnWindows = append(r.turnWindows, turnWindow{from: from, to: t, usage: u})
		return
	}
	if msg.UsageScope == agent.UsageScopeTurn {
		// A turn total replaces (not adds to) the last report for that turn, so
		// the delta is what this report adds. The delta covers the stretch since
		// the previous report, not the whole run.
		if r.turnUsage == nil {
			r.turnUsage = map[string]agent.TokenUsage{}
		}
		prev := r.turnUsage[msg.UsageScope]
		delta := agent.TokenUsage{
			InputTokens:      u.InputTokens - prev.InputTokens,
			OutputTokens:     u.OutputTokens - prev.OutputTokens,
			CacheReadTokens:  u.CacheReadTokens - prev.CacheReadTokens,
			CacheWriteTokens: u.CacheWriteTokens - prev.CacheWriteTokens,
		}
		r.turnUsage[msg.UsageScope] = u
		if delta.InputTokens < 0 || delta.OutputTokens < 0 || delta.CacheReadTokens < 0 {
			// The backend restarted its counter (a retried request). Credit
			// nothing rather than double-count the whole turn.
			r.turnUsageSet = true
			return
		}
		u = delta
		r.turnUsageSet = true
		if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 {
			return
		}
		from := r.lastTurnAt
		if from.IsZero() {
			from = r.startedAt
		}
		r.lastTurnAt = t
		r.hasTurn = true
		r.turnWindows = append(r.turnWindows, turnWindow{
			from: from, to: t, usage: u,
		})
		return
	}
	r.turnUsageSet = true
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 {
		return
	}
	r.hasRequest = true
	r.recordUsage(u, t)
}

// recordUsage credits usage to the interval open at t — or, when no model
// interval is open, holds it for finish(), which finds the interval it belongs
// to rather than dropping the provider's figure.
func (r *runTelemetry) recordUsage(u agent.TokenUsage, t time.Time) {
	if r.state != spanGenerating && r.state != spanThinking {
		// The usage belongs to the request whose output is arriving; providers
		// stamp it on that message. A message that carried only a tool call left
		// no model interval open, so the figure is attributed to the model
		// interval that preceded the call.
		r.pendingUsage = append(r.pendingUsage, pendingUsage{at: t, usage: u, source: tokenSourceProvider})
		return
	}
	r.creditOpenState(u)
}

// creditOpenState adds usage to the currently open interval. The interval is
// appended when it closes, so the credit is held on the tracker until then.
func (r *runTelemetry) creditOpenState(u agent.TokenUsage) {
	r.openInputTokens += u.InputTokens
	r.openOutputTokens += u.OutputTokens
	r.openCachedTokens += u.CacheReadTokens
	if r.openTokenSource == "" {
		r.openTokenSource = tokenSourceProvider
	}
}

// callKey names a call for the tracker: the provider's id when present, else a
// synthetic one so the call can still be tracked and closed.
func (r *runTelemetry) callKey(callID string) (key string, synthetic bool) {
	if callID != "" {
		return callID, false
	}
	r.nextAnon++
	return fmt.Sprintf("\x00anon-%d", r.nextAnon), true
}

// openTool registers a tool call and gives it the exclusive lane when it is the
// only one outstanding. A call that starts while another owns the lane does not
// take it — it runs beside it — but its start and end are still recorded, so its
// true lifetime is persisted (see callLifetimes).
func (r *runTelemetry) openTool(msg agent.Message, t time.Time) {
	// A tool call that follows a tool result means the model was re-invoked and
	// decided what to do next in that gap. The daemon cannot see the provider's
	// first-token boundary, but it does know the gap ended in a model action, so
	// the honest label is `thinking` rather than "waiting for the reply" — the
	// first wait_reply of a run (before any output at all) is the only one that
	// is literally waiting for a first byte.
	if r.state == spanWaitReply && r.producedOutput {
		r.state = spanThinking
	}
	r.producedOutput = true
	// A call that starts while another owns the lane runs beside it: the lane
	// stays open on the call the run is blocked on, and the newcomer keeps its
	// own true start and end. Only a call that finds the lane free takes the
	// clock, closing whatever was open.
	if r.laneOwner == "" {
		r.closeState(t)
	}

	key, synthetic := r.callKey(msg.CallID)
	if _, dup := r.outstanding[key]; dup {
		// A repeated call id while the first is still open is a provider replay;
		// the original keeps its identity and its result closes it.
		return
	}
	call := &openToolCall{
		key:    key,
		callID: msg.CallID,
		tool:   msg.Tool,
		isExec: IsExecCommandTool(msg.Tool),
		start:  t,
	}
	if synthetic {
		// The tracker's key is synthetic; keep the wire call id empty so a
		// consumer is not handed an identifier the provider never issued.
		call.callID = ""
	}
	r.outstanding[key] = call
	r.calls = append(r.calls, call)
	if r.laneOwner == "" {
		r.laneOwner = key
		r.laneStart = t
		r.state = call.stateKind()
		r.stateStart = t
		r.laneCallID, r.laneToolName = call.callID, call.tool
	}
}

func (c *openToolCall) stateKind() string {
	if c.isExec {
		return spanExecCmd
	}
	return spanTool
}

// closeToolCall closes the call the result names. It reports whether a call was
// actually closed: an unmatched result changes nothing, because crediting one
// call's completion to another is exactly how a 1 s command was once recorded
// as 5 s.
//
// Three cases, all decided by identity rather than by "whichever call is open":
//   - the result names an outstanding call: it closes at t, whether or not it
//     is the one that owns the lane;
//   - the result names a call that already closed: nothing is outstanding, and
//     a duplicate result must not shift anything;
//   - the result names a call never seen: a backend bug or a reconnect
//     mid-stream; there is no interval to close, and inventing one would
//     double-count the clock.
//
// A result with no id at all matches the oldest outstanding call, since
// providers emit one result per call and an id-less stream is in start order.
func (r *runTelemetry) closeToolCall(msg agent.Message, t time.Time) bool {
	key := msg.CallID
	call, ok := r.outstanding[key]
	if !ok {
		if msg.CallID != "" {
			return false
		}
		key, call = r.oldestOutstanding()
		if call == nil {
			return false
		}
	}
	delete(r.outstanding, key)
	call.end = t
	if r.laneOwner == key {
		// The call's exclusive interval ends now; closing the open interval
		// writes its lane row (with this call's id), so the run's clock is never
		// left without an owner.
		call.laneMs += maxInt64(0, t.Sub(r.laneStart).Milliseconds())
		r.closeState(t)
		r.laneOwner = ""
		// The lane passes to the call that has been outstanding longest, from
		// now: that is the interval in which the run is actually blocked on it.
		if nextKey, next := r.oldestOutstanding(); next != nil {
			r.laneOwner = nextKey
			r.laneStart = t
			r.state = next.stateKind()
			r.stateStart = t
			r.laneCallID, r.laneToolName = next.callID, next.tool
		} else {
			r.state = spanWaitReply
			r.stateStart = t
		}
	}
	// A background handle is the difference between "the model has not spoken
	// yet" and "the model is waiting on a subtask it handed off". Both look like
	// silence in the message stream, and conflating them is exactly the blindness
	// REQ-502 exists to remove.
	if IsBackgroundTool(call.tool) || toolResultLaunchedInBackground(msg.Output) {
		r.background = &backgroundCall{tool: call.tool, at: t}
		if len(r.outstanding) == 0 {
			r.state = spanWaitBG
			r.stateStart = t
		}
		return true
	}
	if len(r.outstanding) == 0 && r.laneOwner == "" {
		// The model has not spoken since the tool returned: the run is again
		// waiting for its reply.
		r.state = spanWaitReply
		r.stateStart = t
	}
	return true
}

// oldestOutstanding returns the earliest-started call still running.
func (r *runTelemetry) oldestOutstanding() (string, *openToolCall) {
	var best string
	var bestCall *openToolCall
	for key, call := range r.outstanding {
		if bestCall == nil || call.start.Before(bestCall.start) ||
			(call.start.Equal(bestCall.start) && call.key < bestCall.key) {
			best, bestCall = key, call
		}
	}
	return best, bestCall
}

func toolResultLaunchedInBackground(output string) bool {
	return strings.Contains(output, `"async_launched"`) || strings.Contains(output, "async_launched")
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// addRunUsage records a run-level usage total: the fallback used when a backend
// reports no per-request or per-turn figures at all.
//
// It is deliberately not the primary path. A run total cannot say which request
// spent which tokens, so attributing it needs the intervals as a distribution
// base and the result is an apportionment — reported as such, never presented as
// a measurement.
func (r *runTelemetry) addRunUsage(usage agent.TokenUsage, t time.Time) {
	if usage.InputTokens <= 0 && usage.OutputTokens <= 0 && usage.CacheReadTokens <= 0 {
		return
	}
	if r.hasRequest || r.hasTurn {
		// The provider's own figures are authoritative; a run total on top of
		// them would double the bill.
		return
	}
	r.runTotal = &usage
}

// modelIntervals indexes the intervals a model's work occupies, in order. A
// tool interval is excluded: its duration belongs to the tool, and the provider's
// prompt evaluation happened around it.
func (r *runTelemetry) modelIntervals() []int {
	var idx []int
	for i, span := range r.spans {
		if span.CallID != "" || span.Overlap {
			continue
		}
		if span.StateKind == spanGenerating || span.StateKind == spanThinking {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		// No model interval survived (a run that only ran tools and died): the
		// tokens still belong to the run, so they land on the last interval.
		if len(r.spans) > 0 {
			idx = append(idx, len(r.spans)-1)
		}
	}
	return idx
}

// apportionUsage distributes a run total across model intervals by wall time.
// It runs at finish(), after the interval list is final.
func (r *runTelemetry) apportionUsage(total agent.TokenUsage) {
	idx := r.modelIntervals()
	if len(idx) == 0 {
		r.spans = append(r.spans, telemetrySpan{
			StateKind: spanGenerating, StartedAt: r.startedAt, EndedAt: r.startedAt,
			InputTokens: total.InputTokens, OutputTokens: total.OutputTokens,
			CachedInputTokens: total.CacheReadTokens,
			InferenceTokens:   total.InputTokens + total.CacheReadTokens,
			TokenSource:       tokenSourceApportioned,
		})
		return
	}
	// Prompt tokens follow wall time: a longer model interval processed more of
	// the prompt. Output tokens split evenly, because the daemon has no signal
	// that says which interval produced more text. The last recipient takes the
	// remainder, so rounding never loses or invents a token.
	weights := make([]int64, len(idx))
	var totalWeight int64
	for k, i := range idx {
		w := r.spans[i].duration().Milliseconds()
		if w <= 0 {
			w = 1
		}
		weights[k] = w
		totalWeight += w
	}
	remainingIn, baseIn := total.InputTokens, total.InputTokens
	remainingOut, baseOut := total.OutputTokens, total.OutputTokens
	remainingCached, baseCached := total.CacheReadTokens, total.CacheReadTokens
	for k, i := range idx {
		last := k == len(idx)-1
		shareIn := apportionShare(remainingIn, baseIn, weights[k], totalWeight, last)
		shareOut := apportionShare(remainingOut, baseOut, weights[k], totalWeight, last)
		shareCached := apportionShare(remainingCached, baseCached, weights[k], totalWeight, last)
		r.spans[i].InputTokens += shareIn
		r.spans[i].OutputTokens += shareOut
		r.spans[i].CachedInputTokens += shareCached
		r.spans[i].InferenceTokens += shareIn + shareCached
		r.spans[i].TokenSource = tokenSourceApportioned
		remainingIn -= shareIn
		remainingOut -= shareOut
		remainingCached -= shareCached
	}
}

// apportionShare returns this interval's share of the tokens still unassigned:
// `share` of the original `base`, capped at `remaining`. The last recipient takes
// whatever remains, so rounding never loses or invents a token.
func apportionShare(remaining, base, weight, totalWeight int64, last bool) int64 {
	if last {
		return remaining
	}
	if totalWeight <= 0 || base <= 0 || remaining <= 0 {
		return 0
	}
	share := base * weight / totalWeight
	if share > remaining {
		share = remaining
	}
	if share < 0 {
		return 0
	}
	return share
}

// finish closes every open interval at end, fills the holes the message stream
// left, attributes any usage that arrived without an open model interval, and
// returns the complete span list in wall-clock order.
//
// A zero end falls back to the run start, so a run that died before its first
// message still yields a row instead of an interval stretching to the present.
func (r *runTelemetry) finish(end time.Time) []telemetrySpan {
	if end.IsZero() {
		end = r.startedAt
	}
	// Calls still running when the run stopped end here; their true lifetime is
	// the part of them the run observed.
	for _, call := range r.outstanding {
		if call.end.IsZero() {
			call.end = end
		}
		if r.laneOwner == call.key {
			call.laneMs += maxInt64(0, end.Sub(r.laneStart).Milliseconds())
			r.laneOwner = ""
		}
	}
	r.outstanding = map[string]*openToolCall{}
	r.closeState(end)
	r.tileGaps(end)
	r.addCallLifetimes()
	r.attributePendingUsage()
	r.attributeTurnUsage()
	if r.runTotal != nil {
		r.apportionUsage(*r.runTotal)
	}
	r.labelTokenSource()
	return sortedSpans(r.spans)
}

// addCallLifetimes persists each call's true lifetime next to the lane row that
// the tiling already carries.
//
// The two rows answer two different questions and must not be added together:
//
//   - the lane row (`tool`/`exec_cmd`, call id) is the run's exclusive clock —
//     the interval in which this call was what the run was blocked on;
//   - the extra row carries the call's real start-to-result lifetime. For a call
//     that owned the lane throughout, the two are identical and no extra row is
//     written. For one truncated by a parallel call, the extra row is how a 2 s
//     read that overlapped a 1 s bash is still recorded as 2 s.
//
// The extra row is flagged so a consumer summing wall clock skips it, and it
// carries the call id so a reader can pair it with the lane row. Its state is
// the call's own state, so a per-call view reads it naturally.
func (r *runTelemetry) addCallLifetimes() {
	for _, call := range r.calls {
		trueMs := call.end.Sub(call.start).Milliseconds()
		if trueMs < 0 {
			trueMs = 0
		}
		if trueMs <= call.laneMs {
			// The lane already holds the whole lifetime.
			continue
		}
		r.spans = append(r.spans, telemetrySpan{
			StateKind: call.stateKind(),
			ToolName:  call.tool,
			CallID:    call.callID,
			StartedAt: call.start,
			EndedAt:   call.end,
			Overlap:   true,
		})
	}
}

// attributeTurnUsage spreads each turn's measured figure over the model
// intervals it covers, so a turn containing several invocations is accounted for
// without claiming any single request was measured.
//
// The split is by wall time within the turn window for the same reason
// apportionUsage uses it: a turn total cannot say which invocation spent what,
// and the only signal available is how long each interval lasted. The figure is
// the provider's own measurement of the turn, so the rows are labelled
// `provider_turn` — exact in total, inexact per request — and `provider` stays
// reserved for a figure a provider attached to one invocation.
func (r *runTelemetry) attributeTurnUsage() {
	for _, window := range r.turnWindows {
		var idx []int
		var measured int
		for i, span := range r.spans {
			if span.CallID != "" || span.Overlap {
				continue
			}
			if span.StateKind != spanGenerating && span.StateKind != spanThinking {
				continue
			}
			if !span.StartedAt.Before(window.to) || !span.EndedAt.After(window.from) {
				continue
			}
			if span.TokenSource == tokenSourceProvider {
				// A figure the provider attached to this one invocation is
				// stronger evidence than a turn-wide split, and adding the turn's
				// share on top would count the same tokens twice.
				measured++
				continue
			}
			idx = append(idx, i)
		}
		if measured > 0 && len(idx) == 0 {
			// Every invocation the turn covered was measured individually; the
			// turn figure is redundant, not additional.
			continue
		}
		if len(idx) == 0 {
			// No model interval to split over (an empty turn, or usage that
			// arrived before the first byte). Keep the provider's total on the
			// nearest model interval so it is not lost.
			if i := r.usageRecipient(window.to); i >= 0 && r.spans[i].TokenSource != tokenSourceProvider {
				r.spans[i].InputTokens += window.usage.InputTokens
				r.spans[i].OutputTokens += window.usage.OutputTokens
				r.spans[i].CachedInputTokens += window.usage.CacheReadTokens
				r.spans[i].InferenceTokens += window.usage.InputTokens + window.usage.CacheReadTokens
				r.spans[i].TokenSource = tokenSourceProviderTurn
			}
			continue
		}
		weights := make([]int64, len(idx))
		var totalWeight int64
		for k, i := range idx {
			w := r.spans[i].duration().Milliseconds()
			if w <= 0 {
				w = 1
			}
			weights[k] = w
			totalWeight += w
		}
		remainingIn, remainingOut, remainingCached := window.usage.InputTokens, window.usage.OutputTokens, window.usage.CacheReadTokens
		for k, i := range idx {
			last := k == len(idx)-1
			shareIn := apportionShare(remainingIn, window.usage.InputTokens, weights[k], totalWeight, last)
			shareOut := apportionShare(remainingOut, window.usage.OutputTokens, weights[k], totalWeight, last)
			shareCached := apportionShare(remainingCached, window.usage.CacheReadTokens, weights[k], totalWeight, last)
			r.spans[i].InputTokens += shareIn
			r.spans[i].OutputTokens += shareOut
			r.spans[i].CachedInputTokens += shareCached
			r.spans[i].InferenceTokens += shareIn + shareCached
			// A request-level measurement on the same interval is stronger
			// evidence than the turn split; keep it.
			if r.spans[i].TokenSource != tokenSourceProvider {
				r.spans[i].TokenSource = tokenSourceProviderTurn
			}
			remainingIn -= shareIn
			remainingOut -= shareOut
			remainingCached -= shareCached
		}
	}
	r.turnWindows = nil
}

// labelTokenSource marks every token-bearing interval with where its figure came
// from. Unlabelled rows are the run-total apportionment, which sets its own label
// as it distributes.
func (r *runTelemetry) labelTokenSource() {
	for i := range r.spans {
		span := &r.spans[i]
		if span.InputTokens == 0 && span.OutputTokens == 0 && span.CachedInputTokens == 0 {
			span.TokenSource = ""
			continue
		}
		if span.TokenSource == "" {
			span.TokenSource = tokenSourceApportioned
		}
	}
}

// Token provenance. The three labels answer "how exact is this figure?", and a
// consumer that bills or quotes a cache hit rate must show which one it has.
const (
	// tokenSourceProvider is a provider figure for ONE model request: the exact
	// case.
	tokenSourceProvider = "provider"
	// tokenSourceProviderTurn is a provider figure for a whole turn containing
	// several invocations. The total is exact; the per-interval split within the
	// turn is a distribution.
	tokenSourceProviderTurn = "provider_turn"
	// tokenSourceApportioned means the figure is this interval's share of a run
	// total — a distribution, not a measurement.
	tokenSourceApportioned = "apportioned"
)

// tileGaps makes the exclusive lane cover the run's whole wall clock: every hole
// between consecutive lane rows, and the tail from the last one to end, becomes a
// span of its own rather than a missing duration.
//
// Overlap rows are excluded from the tiling input: they deliberately lie on top
// of the lane, and treating them as lane segments would both double-count and
// merge two parallel calls into one lane.
func (r *runTelemetry) tileGaps(end time.Time) {
	kept := make([]telemetrySpan, 0, len(r.spans))
	for _, span := range r.spans {
		if span.Overlap {
			continue
		}
		if span.EndedAt.Equal(span.StartedAt) &&
			span.InputTokens == 0 && span.OutputTokens == 0 && span.CachedInputTokens == 0 {
			continue
		}
		kept = append(kept, span)
	}
	if len(kept) == 0 {
		if end.After(r.startedAt) {
			kept = append(kept, telemetrySpan{
				StateKind: spanWaitReply, StartedAt: r.startedAt, EndedAt: end,
			})
		}
		r.spans = kept
		return
	}
	ordered := sortedSpans(kept)
	filled := make([]telemetrySpan, 0, len(ordered)+2)
	prevEnd := ordered[0].StartedAt
	var prev *telemetrySpan
	for _, span := range ordered {
		if span.StartedAt.After(prevEnd) {
			filled = append(filled, telemetrySpan{
				StateKind: fillerStateBetween(prev, span),
				StartedAt: prevEnd,
				EndedAt:   span.StartedAt,
			})
		}
		if span.StartedAt.Before(prevEnd) {
			// Two lane rows cannot overlap by construction; if one does (a
			// provider replay that moved a start), clip it rather than storing a
			// row that makes the run sum past its clock.
			span.StartedAt = prevEnd
			if span.EndedAt.Before(span.StartedAt) {
				span.EndedAt = span.StartedAt
			}
		}
		filled = append(filled, span)
		last := span
		prev = &last
		if span.EndedAt.After(prevEnd) {
			prevEnd = span.EndedAt
		}
	}
	if end.After(prevEnd) {
		filled = append(filled, telemetrySpan{
			StateKind: tailState(filled[len(filled)-1]),
			StartedAt: prevEnd,
			EndedAt:   end,
		})
	}
	r.spans = filled
}

// fillerStateBetween names a hole between two classified intervals, from what
// the run was doing on either side of it.
func fillerStateBetween(prev *telemetrySpan, next telemetrySpan) string {
	if prev == nil {
		return spanWaitReply
	}
	switch prev.StateKind {
	case spanExecCmd:
		return spanExecCmd
	case spanTool:
		return spanTool
	case spanWaitBG:
		return spanWaitBG
	case spanQueueKey:
		return spanQueueKey
	case spanPendingSched:
		return spanPendingSched
	case spanWaitReply:
		return spanWaitReply
	default:
		return spanThinking
	}
}

// tailState names the interval from the last span to the run's end.
func tailState(last telemetrySpan) string {
	switch last.StateKind {
	case spanExecCmd:
		return spanExecCmd
	case spanTool:
		return spanTool
	case spanThinking, spanGenerating:
		return spanGenerating
	case spanWaitBG:
		return spanWaitBG
	default:
		return spanWaitReply
	}
}

// attributePendingUsage credits per-request usage that arrived without an open
// model interval — the usage of the request whose output the tracker had already
// closed — to the model interval that contains or precedes it, so a provider
// figure is never dropped.
func (r *runTelemetry) attributePendingUsage() {
	pending := r.pendingUsage
	r.pendingUsage = nil
	for _, p := range pending {
		idx := r.usageRecipient(p.at)
		if idx < 0 {
			continue
		}
		r.spans[idx].InputTokens += p.usage.InputTokens
		r.spans[idx].OutputTokens += p.usage.OutputTokens
		r.spans[idx].CachedInputTokens += p.usage.CacheReadTokens
		r.spans[idx].InferenceTokens += p.usage.InputTokens + p.usage.CacheReadTokens
		if r.spans[idx].TokenSource == "" {
			r.spans[idx].TokenSource = p.source
		}
	}
}

// usageRecipient picks the interval a usage report belongs to: the model
// interval that was open at t if one contains it, else the latest model interval
// that started before t, else the first model interval, else the last span.
func (r *runTelemetry) usageRecipient(t time.Time) int {
	firstModel := -1
	best := -1
	for i, span := range r.spans {
		if span.CallID != "" || span.Overlap {
			continue
		}
		if span.StateKind != spanGenerating && span.StateKind != spanThinking {
			continue
		}
		if firstModel < 0 {
			firstModel = i
		}
		if span.StartedAt.After(t) {
			continue
		}
		if best < 0 || span.StartedAt.After(r.spans[best].StartedAt) {
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	if firstModel >= 0 {
		return firstModel
	}
	if len(r.spans) > 0 {
		return len(r.spans) - 1
	}
	return -1
}

// SpanSummary aggregates a run's spans for the handoff log and the API.
type SpanSummary struct {
	Count     int
	TotalMs   int64
	Input     int64
	Output    int64
	CachedIn  int64
	Inference int64
	// TokenSource is the weakest provenance among the token-bearing rows:
	// "provider" when every figure was reported per request, "provider_turn"
	// when the provider measured turns but not individual requests inside them,
	// "apportioned" when any figure was derived from a run total, and "" when the
	// run reported no tokens at all.
	TokenSource string
	// OverlapMs is wall clock covered by more than one tool call at once. It is
	// already included in TotalMs; it is reported separately so a reader can see
	// how much of the run was parallel rather than inferring it from per-call
	// lifetimes.
	OverlapMs  int64
	ByStateMs  map[string]int64
	StartedAt  time.Time
	FinishedAt time.Time
}

// CacheHitRate is cached prompt tokens over the prompt tokens the model was
// invoked with: REQ-501's "Prefix Cache 命中率", defined as 0 when nothing was
// reported rather than as an absent value.
func (s SpanSummary) CacheHitRate() float64 {
	if s.Inference <= 0 {
		return 0
	}
	return float64(s.CachedIn) / float64(s.Inference)
}

// tokenSourceRank orders provenance from strongest to weakest, so a summary can
// keep the weakest figure it saw.
var tokenSourceRank = map[string]int{
	tokenSourceProvider:     0,
	tokenSourceProviderTurn: 1,
	tokenSourceApportioned:  2,
}

// weakerTokenSource returns whichever of two labels is less exact. An empty
// label (a row with no tokens) never weakens a run's provenance.
func weakerTokenSource(a, b string) string {
	if b == "" {
		return a
	}
	if a == "" {
		return b
	}
	if tokenSourceRank[b] > tokenSourceRank[a] {
		return b
	}
	return a
}

func summarizeSpans(spans []telemetrySpan) SpanSummary {
	summary := SpanSummary{ByStateMs: map[string]int64{}}
	for _, span := range spans {
		ms := span.durationMs()
		summary.Count++
		if !span.Overlap {
			// Overlap rows duplicate clock the lane rows already cover; only the
			// exclusive lane sums to the run's wall time.
			summary.TotalMs += ms
		}
		summary.Input += span.InputTokens
		summary.Output += span.OutputTokens
		summary.CachedIn += span.CachedInputTokens
		summary.Inference += span.InferenceTokens
		summary.TokenSource = weakerTokenSource(summary.TokenSource, span.TokenSource)
		if span.Overlap {
			// Parallel rows are reported separately, never stacked into the
			// eight-state breakdown: their clock is already in the lane row.
			continue
		}
		summary.ByStateMs[span.StateKind] += ms
		if summary.StartedAt.IsZero() || span.StartedAt.Before(summary.StartedAt) {
			summary.StartedAt = span.StartedAt
		}
		if span.EndedAt.After(summary.FinishedAt) {
			summary.FinishedAt = span.EndedAt
		}
	}
	summary.OverlapMs = concurrentCallMs(spans)
	return summary
}

// concurrentCallMs is wall clock during which more than one tool call was in
// flight. It is derived from each call's TRUE interval (the longest row carrying
// its id), not from the lane rows, because the lane only ever names one call and
// would report zero overlap by construction.
//
// A sweep over the interval boundaries counts how many calls are open at once;
// every segment with at least two open is parallel. It is separate from TotalMs,
// which is the exclusive lane and therefore already free of double counting.
func concurrentCallMs(spans []telemetrySpan) int64 {
	type bound struct {
		at  time.Time
		key string
	}
	trueSpan := map[string]telemetrySpan{}
	for _, span := range spans {
		if span.CallID == "" {
			continue
		}
		if prev, ok := trueSpan[span.CallID]; !ok || span.duration() > prev.duration() {
			trueSpan[span.CallID] = span
		}
	}
	if len(trueSpan) < 2 {
		return 0
	}
	bounds := make([]bound, 0, 2*len(trueSpan))
	for key, span := range trueSpan {
		bounds = append(bounds, bound{at: span.StartedAt, key: key})
		bounds = append(bounds, bound{at: span.EndedAt})
	}
	sort.Slice(bounds, func(i, j int) bool { return bounds[i].at.Before(bounds[j].at) })
	open := 0
	var total int64
	for i := 0; i+1 < len(bounds); i++ {
		if bounds[i].key != "" {
			open++
		} else {
			open--
		}
		if open >= 2 {
			total += bounds[i+1].at.Sub(bounds[i].at).Milliseconds()
		}
	}
	return total
}

// CompactStates renders the per-state millisecond totals in spec order, for a
// stable log line and a compact API field.
func CompactStates(byState map[string]int64) string {
	var parts []string
	for _, state := range spanStateOrder {
		if ms, ok := byState[state]; ok {
			parts = append(parts, fmt.Sprintf("%s=%dms", state, ms))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

// HandoffWait splits the server-side queue window — created_at to the daemon's
// claim — into the two waiting states the spec names.
//
// The split is by cause, and only the daemon can observe one of the causes: when
// its execution slots were full it knows it waited for a slot. Time spent in the
// queue without a local slot shortage is the platform holding the run back for a
// reason the daemon cannot see (key-pool contention, provider capacity), which is
// queue_key. Non-positive windows yield nothing.
func HandoffWait(queuedAt, claimedAt time.Time, slotWait time.Duration) (spans []telemetrySpan) {
	if queuedAt.IsZero() || claimedAt.IsZero() || !claimedAt.After(queuedAt) {
		return nil
	}
	if slotWait < 0 {
		slotWait = 0
	}
	if slotWait > claimedAt.Sub(queuedAt) {
		slotWait = claimedAt.Sub(queuedAt)
	}
	schedStart := claimedAt.Add(-slotWait)
	if schedStart.After(queuedAt) && slotWait > 0 {
		spans = append(spans, telemetrySpan{StateKind: spanQueueKey, StartedAt: queuedAt, EndedAt: schedStart})
		queueEnd := schedStart
		spans = append(spans, telemetrySpan{StateKind: spanPendingSched, StartedAt: queueEnd, EndedAt: claimedAt})
		return spans
	}
	spans = append(spans, telemetrySpan{StateKind: spanQueueKey, StartedAt: queuedAt, EndedAt: claimedAt})
	return spans
}

// PreRunWait is one interval the daemon observed before the agent process
// existed — today, the contended local_directory path mutex.
type PreRunWait struct {
	State string
	Start time.Time
	End   time.Time
}

func (w PreRunWait) span() (telemetrySpan, bool) {
	if w.Start.IsZero() || w.End.IsZero() || w.End.Before(w.Start) {
		return telemetrySpan{}, false
	}
	state := w.State
	if state == "" {
		state = spanPendingSched
	}
	return telemetrySpan{StateKind: state, StartedAt: w.Start, EndedAt: w.End}, true
}

// telemetryRun is the nil-safe, mutex-guarded tracker the drain loop and the
// result path share. A nil receiver is a valid no-op so call sites never need a
// branch.
type telemetryRun struct {
	mu sync.Mutex
	t  *runTelemetry
	// reported makes finish+ship single-shot. handleTask registers the
	// finalization (so every early return is covered) and runTask registers it
	// again for the normal path; only the first call finishes and ships.
	reported bool
	// claimedAt is when the daemon received the task. The pre-run windows are
	// measured against it rather than against runTask's start, so the interval a
	// contended local_directory lock already accounts for is not counted twice.
	claimedAt time.Time
}

// telemetryContextKey carries the task's tracker from handleTask (which owns the
// whole task lifetime, including the local_directory wait) into runTask.
type telemetryContextKey struct{}

func withRunTelemetry(ctx context.Context, run *telemetryRun) context.Context {
	return context.WithValue(ctx, telemetryContextKey{}, run)
}

func runTelemetryFrom(ctx context.Context) *telemetryRun {
	run, _ := ctx.Value(telemetryContextKey{}).(*telemetryRun)
	return run
}

// claimInstant is when the daemon received the task.
func (r *telemetryRun) claimInstant() time.Time {
	if r == nil || r.claimedAt.IsZero() {
		return time.Now()
	}
	return r.claimedAt
}

// seedHandoff accounts for the part of the run's life the daemon never saw:
// created -> dispatched is the platform holding the task (no key or capacity to
// hand it over), and dispatched -> claim is delivery plus local readiness.
//
// Both ends are the server's own instants, so a daemon with a skewed clock
// cannot invent queue time. A server predating these fields sends neither, and
// the window is left unaccounted rather than guessed at — an empty interval is
// better than a fabricated one.
func (r *telemetryRun) seedHandoff(task Task) {
	if r == nil || r.t == nil {
		return
	}
	claimedAt := r.claimInstant()
	created, ok := parseTaskInstant(task.CreatedAt)
	if !ok {
		return
	}
	dispatchedAt := claimedAt
	if dispatched, ok := parseTaskInstant(task.DispatchedAt); ok && dispatched.After(created) && !dispatched.After(claimedAt) {
		dispatchedAt = dispatched
	}
	r.addWaitSpans(HandoffWait(created, dispatchedAt, 0))
	r.addPreRunWait(PreRunWait{State: spanPendingSched, Start: dispatchedAt, End: claimedAt})
}

// addResultUsage records the run's final usage map as the fallback total.
//
// This is NOT the primary attribution path any more. A backend that reports
// per-request usage (Claude's assistant messages, Codex's turn events) already
// credited each interval as the message arrived, and this becomes a no-op so the
// bill is not doubled. Only a backend that reports nothing but a run total falls
// through to here, where the total is apportioned across model intervals and
// every derived figure is labelled an estimate (see measuredTokens).
func (r *telemetryRun) addResultUsage(usage map[string]agent.TokenUsage) {
	if r == nil || r.t == nil || len(usage) == 0 {
		return
	}
	var total agent.TokenUsage
	for _, u := range usage {
		total.InputTokens += u.InputTokens
		total.OutputTokens += u.OutputTokens
		total.CacheReadTokens += u.CacheReadTokens
	}
	if total.InputTokens == 0 && total.OutputTokens == 0 && total.CacheReadTokens == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.addRunUsage(total, time.Now())
}

// addWaitSpans records queue-side intervals resolved by the caller.
func (r *telemetryRun) addWaitSpans(spans []telemetrySpan) {
	if r == nil || r.t == nil || len(spans) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.spans = append(r.t.spans, spans...)
}

// addPreRunWait records an interval the daemon observed before the agent process
// existed. It is reflected into the tracker's opening span list so ordering is
// preserved: pre-run waits always precede anything the message stream produces.
func (r *telemetryRun) addPreRunWait(wait PreRunWait) {
	if r == nil || r.t == nil {
		return
	}
	span, ok := wait.span()
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.spans = append(r.t.spans, span)
}

func (r *telemetryRun) observe(msg agent.Message, at time.Time) {
	if r == nil || r.t == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.observe(msg, at)
}

func (r *telemetryRun) addRunUsage(usage agent.TokenUsage, at time.Time) {
	if r == nil || r.t == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.addRunUsage(usage, at)
}

func (r *telemetryRun) finish(at time.Time) []telemetrySpan {
	if r == nil || r.t == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.t.finish(at)
}

// telemetryReporter ships finished spans to the server. It is the only part of
// this file that touches the network, and it never fails a run: telemetry is
// observability, so a rejected batch is logged and dropped rather than turning a
// completed task into a failed one.
type telemetryReporter struct {
	client *Client
	log    *slog.Logger
	// spool keeps an undeliverable report until the endpoint takes it. Nil means
	// no durable spool is configured (an embedded test daemon); the report is
	// then attempted once and logged, never retried.
	spool *telemetrySpool
}

// telemetryChunk is how many spans one POST carries. The server accepts up to
// its own (larger) limit; sending well under it means a big run is written in
// several independently replayable batches instead of one body that either
// arrives whole or is lost whole.
const telemetryChunk = 400

// telemetryChunkAttempts is how many times one chunk is tried. The rows are
// identified by a deterministic id and the insert upserts, so a retry after a
// lost response — the common failure, since the run has already ended — cannot
// duplicate a span.
const telemetryChunkAttempts = 2

// telemetrySendBudget bounds the whole send. It is deliberately small: the run
// has already finished, so this work is pure observability, and a server that is
// unreachable or slow must cost a bounded amount of time rather than holding a
// concurrency slot that the next queued run is waiting for.
const telemetrySendBudget = 5 * time.Second

// telemetryMaxInFlightReports caps how many detached report goroutines may be
// sending at once. The sweeper takes over for runs beyond the cap.
const telemetryMaxInFlightReports = 16

var telemetryInFlightReports = make(chan struct{}, telemetryMaxInFlightReports)

func (r *telemetryReporter) report(ctx context.Context, taskID string, spans []telemetrySpan) {
	if r == nil || r.client == nil || r.log == nil || len(spans) == 0 {
		return
	}
	summary := summarizeSpans(spans)
	// The run is over, so the parent context is usually already cancelled. A
	// detached context is what lets the final batches leave.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telemetrySendBudget)
	defer cancel()

	if r.spool != nil && !r.spool.claim(taskID) {
		// A sweeper is already sending this run. Its result supersedes this
		// attempt, and sending twice would only race.
		return
	}
	if r.spool != nil {
		defer r.spool.release(taskID)
	}
	persisted, missing := r.deliver(sendCtx, taskID, spans, telemetrySendBudget)
	if len(missing) > 0 {
		// Retain the whole undelivered remainder and retry it after the endpoint
		// recovers. This is the difference between a failed upload and lost
		// telemetry: the run is finished, so nothing else will ever resend it.
		if r.spool == nil {
			r.log.Warn("run telemetry incomplete and not spooled",
				"task", shortID(taskID), "persisted", persisted, "failed", len(missing), "total", len(spans))
			return
		}
		r.spool.prune()
		if err := r.spool.save(taskID, missing); err != nil {
			r.log.Warn("run telemetry spool failed",
				"task", shortID(taskID), "failed", len(missing), "error", err)
		} else {
			r.log.Warn("run telemetry retained for replay",
				"task", shortID(taskID), "persisted", persisted, "retained", len(missing),
				"spool", r.spool.String())
		}
		return
	}
	if r.spool != nil {
		r.spool.remove(taskID)
	}
	r.log.Info("run telemetry persisted",
		"task", shortID(taskID),
		"spans", summary.Count,
		"wall_ms", summary.TotalMs,
		"states", CompactStates(summary.ByStateMs),
		"input_tokens", summary.Input,
		"output_tokens", summary.Output,
		"cached_input_tokens", summary.CachedIn,
		"token_source", summary.TokenSource,
	)
}

// sendChunk posts one batch, retrying a transient failure. The retry is safe
// because the batch is idempotent on the server.
func (r *telemetryReporter) sendChunk(ctx context.Context, taskID string, payload []TaskTelemetrySpanData) error {
	var err error
	for attempt := 0; attempt < telemetryChunkAttempts; attempt++ {
		if attempt > 0 {
			// Back off a little; the endpoint is usually idle by now, but a
			// refreshing server may need the moment.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
			}
		}
		if err = r.client.ReportTaskTelemetry(ctx, taskID, TaskTelemetryBatchRequest{Spans: payload}); err == nil {
			return nil
		}
	}
	return err
}

func spanPayload(spans []telemetrySpan) []TaskTelemetrySpanData {
	payload := make([]TaskTelemetrySpanData, 0, len(spans))
	for _, span := range spans {
		payload = append(payload, TaskTelemetrySpanData{
			StateKind:         span.StateKind,
			ToolName:          span.ToolName,
			CallID:            span.CallID,
			StartedAt:         span.StartedAt.UTC().Format(time.RFC3339Nano),
			EndedAt:           span.EndedAt.UTC().Format(time.RFC3339Nano),
			DurationMs:        span.durationMs(),
			InputTokens:       span.InputTokens,
			OutputTokens:      span.OutputTokens,
			CachedInputTokens: span.CachedInputTokens,
			InferenceTokens:   span.InferenceTokens,
			TokenSource:       span.TokenSource,
			Parallelism:       span.Overlap,
		})
	}
	return payload
}

// report finishes the tracker, logs the eight-state rollup, and ships the spans.
//
// Finalization and staging are synchronous so a restart can recover a finished
// run even if its first upload never returns. Network delivery runs on a detached
// goroutine with its own bounded budget, because this runs from runTask's defer
// and the caller's slot must come back immediately. A slow or unreachable
// telemetry endpoint is the normal failure of a finished run (the server may be
// restarting, the network gone), and it must never delay the next queued run.
//
// The returned channel closes when the send has finished or been dropped, which
// tests use to observe the outcome without sleeping.
func (r *telemetryRun) report(ctx context.Context, d *Daemon, taskID string) <-chan struct{} {
	done := make(chan struct{})
	if r == nil || r.t == nil {
		close(done)
		return done
	}
	r.mu.Lock()
	if r.reported {
		r.mu.Unlock()
		close(done)
		return done
	}
	r.reported = true
	r.mu.Unlock()
	// Count the finalization itself, not the rows it produces: a run that failed
	// in the first millisecond legitimately has no interval, but it must still
	// be finalized exactly once. Tests use this to prove every exit path
	// registers.
	d.telemetryFinalized.Add(1)
	spans := r.finish(time.Now())
	if len(spans) == 0 {
		close(done)
		return done
	}
	summary := summarizeSpans(spans)
	d.logger.Debug("run telemetry finished",
		"task", shortID(taskID),
		"spans", summary.Count,
		"wall_ms", summary.TotalMs,
		"states", CompactStates(summary.ByStateMs),
	)
	reporter := d.telemetryReporter()
	staged := false
	if reporter.spool != nil {
		reporter.spool.prune()
		if err := reporter.spool.save(taskID, spanPayload(spans)); err != nil {
			reporter.log.Warn("run telemetry staging failed", "task", shortID(taskID), "error", err)
		} else {
			staged = true
		}
	}
	select {
	case telemetryInFlightReports <- struct{}{}:
	default:
		if staged {
			reporter.log.Debug("run telemetry deferred at report cap",
				"task", shortID(taskID), "spans", len(spans))
		} else {
			reporter.log.Warn("run telemetry dropped: too many reports already in flight",
				"task", shortID(taskID), "spans", len(spans))
		}
		close(done)
		return done
	}
	go func() {
		defer close(done)
		defer func() { <-telemetryInFlightReports }()
		reporter.report(ctx, taskID, spans)
	}()
	return done
}

// parseTaskInstant parses a wire timestamp from the server. An unparseable or
// absent instant yields false: the caller then falls back to a local estimate
// rather than attributing time to a coin flip.
func parseTaskInstant(raw string) (time.Time, bool) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// sortedSpans returns spans in wall-clock order — the order the store indexes and
// the swimlane renders. Deterministic order is a contract, not decoration, for a
// client that consumes rows as they arrive.
func sortedSpans(spans []telemetrySpan) []telemetrySpan {
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].StartedAt.Equal(spans[j].StartedAt) {
			return spans[i].StateKind < spans[j].StateKind
		}
		return spans[i].StartedAt.Before(spans[j].StartedAt)
	})
	return spans
}
