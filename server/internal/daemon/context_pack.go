package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Startup consensus injection (ISS-11, PRD REQ-602).
//
// Before a proposition node run launches its agent, the daemon asks the server
// for the node's context pack — the LEMMA entries the run may reuse and the
// DEAD_END entries it must not retry — renders it into the run's first prompt,
// and records the injected entity IDs as the first entry of the run's
// transcript. This is startup context only: mid-flight Steer (ISS-03) reaches
// a running session through task inputs and never passes through here.

// contextPackFetchTimeout covers the server's own 10 s embedding budget plus
// the database reads. The pack is advisory, so a slow server costs the run its
// pack, not its start.
const contextPackFetchTimeout = 20 * time.Second

const (
	contextPackMaxTitleBytes   = 200
	contextPackMaxSummaryBytes = 1500
	// contextPackAuditTool names the synthetic transcript entry that records
	// what was injected. It is not a tool the agent can call.
	contextPackAuditTool = "multica_context_pack"
)

// GetTaskContextPack fetches the consensus pack for a task. A task that is not
// a proposition node run gets a pack with an empty NodeID.
func (c *Client) GetTaskContextPack(ctx context.Context, taskID string) (protocol.ContextPack, error) {
	var pack protocol.ContextPack
	err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/context-pack", taskID), &pack)
	return pack, err
}

// contextPackSource is the part of Client that loadContextPack needs.
type contextPackSource interface {
	GetTaskContextPack(ctx context.Context, taskID string) (protocol.ContextPack, error)
}

// loadContextPack returns the pack to inject, or nil when there is nothing to
// inject. It never fails the task: the pack is advisory context.
func loadContextPack(ctx context.Context, src contextPackSource, task Task, taskLog *slog.Logger) *protocol.ContextPack {
	if src == nil || task.ID == "" || task.NodeID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, contextPackFetchTimeout)
	defer cancel()
	pack, err := src.GetTaskContextPack(ctx, task.ID)
	if err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusNotFound {
			// A server predating ISS-11 has no endpoint.
			taskLog.Debug("context pack: endpoint unavailable", "error", err)
		} else {
			taskLog.Warn("context pack: fetch failed; starting without consensus context", "error", err)
		}
		return nil
	}
	if pack.NodeID == "" {
		return nil
	}
	taskLog.Info("context pack injected",
		"node_id", pack.NodeID,
		"lemma_ids", contextPackIDs(pack.Lemmas),
		"dead_end_ids", contextPackIDs(pack.DeadEnds),
		"semantic", pack.Semantic,
	)
	return &pack
}

func contextPackIDs(entries []protocol.ContextPackEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

// buildContextPackBlock renders the pack into the run's first prompt. It
// returns "" when the pack is nil. A node with no consensus yet still gets the
// header, so the agent knows the check was made and found nothing.
func buildContextPackBlock(pack *protocol.ContextPack) string {
	if pack == nil || pack.NodeID == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Project consensus for this node\n\n")
	fmt.Fprintf(&b, "This run works on proposition node `%s`", pack.NodeID)
	if title := clipUTF8(oneLine(pack.NodeTitle), contextPackMaxTitleBytes); title != "" {
		fmt.Fprintf(&b, " — %s", title)
	}
	b.WriteString(". The project has already settled the entries below; they were selected from this node's own branch (the node, its ancestors and its subtree), from project-wide consensus, and from close semantic matches.\n\n")
	if len(pack.DeadEnds) == 0 && len(pack.Lemmas) == 0 {
		b.WriteString("No LEMMA or DEAD_END entries apply to this node yet.\n\n")
		return b.String()
	}
	if len(pack.DeadEnds) > 0 {
		b.WriteString("### Dead ends — do not retry\n\n")
		b.WriteString("Each of these approaches has already failed. Do not attempt one again unless you have concrete new evidence that its failure no longer applies; if so, cite its ID and state that evidence before you start.\n\n")
		writeContextPackEntries(&b, pack.DeadEnds)
	}
	if len(pack.Lemmas) > 0 {
		b.WriteString("### Established lemmas — reuse instead of re-deriving\n\n")
		writeContextPackEntries(&b, pack.Lemmas)
	}
	b.WriteString("Cite entries by ID when you rely on or contradict one.\n\n")
	return b.String()
}

func writeContextPackEntries(b *strings.Builder, entries []protocol.ContextPackEntry) {
	for _, e := range entries {
		fmt.Fprintf(b, "- `%s %s` **%s**", e.Type, e.ID, clipUTF8(oneLine(e.Title), contextPackMaxTitleBytes))
		if e.Relation != "" {
			fmt.Fprintf(b, " _(%s)_", e.Relation)
		}
		if summary := clipUTF8(strings.TrimSpace(e.Summary), contextPackMaxSummaryBytes); summary != "" {
			b.WriteString("\n  ")
			b.WriteString(strings.ReplaceAll(summary, "\n", "\n  "))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clipUTF8 shortens s to at most max bytes without splitting a rune.
func clipUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// contextPackAuditMessages are the first two transcript entries of a node run:
// what was injected, by entity ID. They are reported before the agent starts,
// so they take the lowest sequence numbers of the run.
func contextPackAuditMessages(pack *protocol.ContextPack, seq *atomic.Int32) []TaskMessageData {
	if pack == nil || pack.NodeID == "" {
		return nil
	}
	lemmaIDs, deadEndIDs := contextPackIDs(pack.Lemmas), contextPackIDs(pack.DeadEnds)
	use := TaskMessageData{
		Seq:  int(seq.Add(1)),
		Type: "tool_use",
		Tool: contextPackAuditTool,
		Input: map[string]any{
			"node_id":      pack.NodeID,
			"lemma_ids":    lemmaIDs,
			"dead_end_ids": deadEndIDs,
			"semantic":     pack.Semantic,
		},
	}
	result := TaskMessageData{
		Seq:  int(seq.Add(1)),
		Type: "tool_result",
		Tool: contextPackAuditTool,
		Output: fmt.Sprintf("Selected consensus for node %s: LEMMA [%s]; DEAD_END [%s]",
			pack.NodeID, strings.Join(lemmaIDs, ", "), strings.Join(deadEndIDs, ", ")),
	}
	return []TaskMessageData{use, result}
}
