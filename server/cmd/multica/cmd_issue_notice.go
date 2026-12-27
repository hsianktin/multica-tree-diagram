package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var issueNoticeCmd = &cobra.Command{
	Use:   "notice",
	Short: "Read and answer platform decision notices",
}

var issueNoticeListCmd = &cobra.Command{
	Use:   "list <issue-id>",
	Short: "List notices with their delivery, acknowledgement, decision and successor run",
	Args:  exactArgs(1),
	RunE:  runIssueNoticeList,
}

var issueNoticeDecideCmd = &cobra.Command{
	Use:   "decide <notice-id>",
	Short: "Record the decision a notice asks for and restart its owner",
	Long: "Record one decision for a notice, then carry it out: `request_changes` comments in the issue's existing thread and mentions the owner, " +
		"`reassign` hands the issue over, and `escalate` notifies the member who relays to the user. `accept` and `stop` only record.\n\n" +
		"The command fails when the decision needs a run and none is queued or running. Repeating it with the same decision is safe: " +
		"it finishes missing steps without posting or assigning twice.",
	Args: exactArgs(1),
	RunE: runIssueNoticeDecide,
}

var issueNoticeRedeliverCmd = &cobra.Command{
	Use:   "redeliver <notice-id>",
	Short: "Wake the recipient again if no run received the notice",
	Args:  exactArgs(1),
	RunE:  runIssueNoticeRedeliver,
}

func init() {
	issueCmd.AddCommand(issueNoticeCmd)
	issueNoticeCmd.AddCommand(issueNoticeListCmd, issueNoticeDecideCmd, issueNoticeRedeliverCmd)
	issueNoticeListCmd.Flags().String("output", "table", "Output format: table or json")
	f := issueNoticeDecideCmd.Flags()
	f.String("decision", "", "accept, request_changes, reassign, escalate or stop")
	f.String("rationale", "", "Which criteria are met or missing, with the evidence")
	f.String("next-action", "", "The one next action; the owner receives it as the instruction")
	f.String("to", "", "Owner of the next action by name (default for request_changes: the current assignee)")
	f.String("to-id", "", "Owner of the next action by UUID")
	f.String("recover-by", "", "Deadline: a duration such as 4h, or an RFC3339 time")
	f.String("human-reason", "", "Why no agent can act (required for escalate)")
	f.String("output", "json", "Output format: table or json")
	issueNoticeRedeliverCmd.Flags().String("output", "json", "Output format: table or json")
}

type noticeRecord struct {
	ID                 string  `json:"id"`
	IssueID            string  `json:"issue_id"`
	Kind               string  `json:"kind"`
	RecipientRole      string  `json:"recipient_role"`
	State              string  `json:"state"`
	Overdue            bool    `json:"overdue"`
	DeliveredAt        string  `json:"delivered_at"`
	AckTaskID          *string `json:"ack_task_id"`
	Decision           *string `json:"decision"`
	NextOwnerType      *string `json:"next_owner_type"`
	NextOwnerID        *string `json:"next_owner_id"`
	RecoverBy          *string `json:"recover_by"`
	ReactivationTaskID *string `json:"reactivation_task_id"`
	ReactivationStatus *string `json:"reactivation_status"`
}

type noticeDecision struct {
	Notice           noticeRecord `json:"notice"`
	Replayed         bool         `json:"replayed"`
	ActionMarker     string       `json:"action_marker"`
	ActionCommentID  *string      `json:"action_comment_id"`
	ReplyToCommentID *string      `json:"reply_to_comment_id"`
	OwnerName        string       `json:"owner_name"`
	OwnerAssigned    bool         `json:"owner_assigned"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func runIssueNoticeList(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	ref, err := resolveIssueRef(ctx, client, args[0])
	if err != nil {
		return fmt.Errorf("resolve issue: %w", err)
	}
	path := "/api/issues/" + ref.ID + "/notices"
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		var raw map[string]any
		if err := client.GetJSON(ctx, path, &raw); err != nil {
			return fmt.Errorf("list notices: %w", err)
		}
		return cli.PrintJSON(os.Stdout, raw)
	}
	var out struct {
		Notices []noticeRecord `json:"notices"`
	}
	if err := client.GetJSON(ctx, path, &out); err != nil {
		return fmt.Errorf("list notices: %w", err)
	}
	rows := make([][]string, len(out.Notices))
	for i, n := range out.Notices {
		state := n.State
		if n.Overdue {
			state += " (overdue)"
		}
		rows[i] = []string{n.ID, n.DeliveredAt, n.Kind, n.RecipientRole, state, deref(n.Decision), deref(n.ReactivationTaskID)}
	}
	cli.PrintTable(os.Stdout, []string{"NOTICE", "DELIVERED", "KIND", "ROLE", "STATE", "DECISION", "SUCCESSOR RUN"}, rows)
	return nil
}

// parseRecoverBy accepts a duration from now or an RFC3339 time.
func parseRecoverBy(s string, now time.Time) (string, error) {
	if s == "" {
		return "", nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return "", fmt.Errorf("--recover-by must be in the future")
		}
		return now.Add(d).UTC().Format(time.RFC3339), nil
	}
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", fmt.Errorf("--recover-by must be a duration such as 4h or an RFC3339 time")
	}
	return at.UTC().Format(time.RFC3339), nil
}

func runIssueNoticeDecide(cmd *cobra.Command, args []string) error {
	flag := func(name string) string { v, _ := cmd.Flags().GetString(name); return strings.TrimSpace(v) }
	decision, rationale, next, human := flag("decision"), flag("rationale"), flag("next-action"), flag("human-reason")
	if decision == "" || rationale == "" || next == "" {
		return fmt.Errorf("--decision, --rationale and --next-action are required")
	}
	recoverBy, err := parseRecoverBy(flag("recover-by"), time.Now())
	if err != nil {
		return err
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	body := map[string]any{"decision": decision, "rationale": rationale, "next_action": next, "human_reason": human}
	if recoverBy != "" {
		body["recover_by"] = recoverBy
	}
	if cmd.Flags().Changed("to") || cmd.Flags().Changed("to-id") {
		ownerType, ownerID, _, err := pickAssigneeFromFlags(ctx, client, cmd, "to", "to-id", issueAssigneeKinds)
		if err != nil {
			return fmt.Errorf("resolve next owner: %w", err)
		}
		body["next_owner_type"], body["next_owner_id"] = ownerType, ownerID
	}
	base := "/api/decision-notices/" + args[0]
	var d noticeDecision
	if err := client.PostJSON(ctx, base+"/decision", body, &d); err != nil {
		return fmt.Errorf("record decision: %w", err)
	}
	if err := carryOutDecision(ctx, client, d, decision, rationale, next, human); err != nil {
		return fmt.Errorf("decision %s is recorded, but it was not carried out: %w. Run the same command again to finish it", decision, err)
	}
	var final noticeRecord
	if err := client.PostJSON(ctx, base+"/reactivation", map[string]any{}, &final); err != nil {
		return fmt.Errorf("decision %s is recorded, but its successor run could not be checked: %w", decision, err)
	}
	if final.State == "awaiting_run" {
		return fmt.Errorf("decision %s is recorded, but %s has no queued or running run on issue %s. "+
			"Check that the agent is available and the issue is not in backlog (`multica issue runs %s`)", decision, d.OwnerName, final.IssueID, final.IssueID)
	}
	if final.ReactivationTaskID != nil {
		fmt.Fprintf(os.Stderr, "Decision %s recorded. %s run %s is %s.\n", decision, d.OwnerName, *final.ReactivationTaskID, deref(final.ReactivationStatus))
	} else {
		fmt.Fprintf(os.Stderr, "Decision %s recorded.\n", decision)
	}
	if output, _ := cmd.Flags().GetString("output"); output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, final)
}

// carryOutDecision performs the step a decision implies through the ordinary
// comment and assignment endpoints. Each step is skipped when already done.
func carryOutDecision(ctx context.Context, client *cli.APIClient, d noticeDecision, decision, rationale, next, human string) error {
	issuePath := "/api/issues/" + d.Notice.IssueID
	switch decision {
	case "reassign":
		if d.OwnerAssigned {
			return nil
		}
		return client.PutJSON(ctx, issuePath, map[string]any{
			"assignee_type": deref(d.Notice.NextOwnerType), "assignee_id": deref(d.Notice.NextOwnerID),
			"handoff_note": next + "\n\nWhy this was reassigned: " + rationale,
		}, nil)
	case "request_changes", "escalate":
		if d.ActionCommentID != nil {
			return nil
		}
		mention := fmt.Sprintf("[@%s](mention://%s/%s)", d.OwnerName, deref(d.Notice.NextOwnerType), deref(d.Notice.NextOwnerID))
		var b strings.Builder
		if decision == "escalate" {
			fmt.Fprintf(&b, "%s This issue needs a decision from the user.\n\n- Needed: %s\n- Why an agent cannot do it: %s\n- Evidence: %s\n", mention, next, human, rationale)
		} else {
			fmt.Fprintf(&b, "%s Changes requested.\n\n- Next action: %s\n- Why: %s\n", mention, next, rationale)
		}
		if d.Notice.RecoverBy != nil {
			fmt.Fprintf(&b, "- Needed by: %s\n", *d.Notice.RecoverBy)
		}
		b.WriteString("\n" + d.ActionMarker)
		body := map[string]any{"content": b.String()}
		if d.ReplyToCommentID != nil {
			body["parent_id"] = *d.ReplyToCommentID
		}
		var posted map[string]any
		return client.PostJSON(ctx, issuePath+"/comments", body, &posted)
	}
	return nil
}

func runIssueNoticeRedeliver(cmd *cobra.Command, args []string) error {
	client, err := newAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var out noticeRecord
	if err := client.PostJSON(ctx, "/api/decision-notices/"+args[0]+"/redeliver", map[string]any{}, &out); err != nil {
		return fmt.Errorf("redeliver notice: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Notice %s is %s.\n", out.ID, out.State)
	if output, _ := cmd.Flags().GetString("output"); output == "table" {
		return nil
	}
	return cli.PrintJSON(os.Stdout, out)
}
