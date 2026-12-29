---
name: multica-projects-and-resources
description: "Use when creating, inspecting, updating, or debugging Multica projects and their resources, files, conversation pins, Research trees and reports."
user-invocable: false
allowed-tools: Bash(multica *)
---

# Multica Projects and Resources

## Quick start

Projects are durable context containers. Resources attached to a project can affect future agent tasks.

```bash
multica project list --output json
multica project create --title "<title>" --mode research --output json
multica project update <project-id> --mode research --dry-run
multica project update <project-id> --mode research
multica project update <project-id> --mode development --dry-run
multica project update <project-id> --mode development
multica project get <project-id> --output json
multica project resource list <project-id> --output json
```

Project resources are mutated through project resource commands/endpoints. Issue
comments do not create durable project resources.

## Files in both project modes

```bash
multica project files list <project>
multica attachment download <attachment-id>
multica project resource list <project> --output json
multica project files list <project> --path notes
multica project files download <project> notes/result.md --file ./original.md
multica project files save <project> notes/result.md --base-file ./original.md --file ./edited.md
multica project files attach <project> notes/result.md --issue <issue-id>
```

The root lists issue and comment attachments. Use their IDs with the attachment command. Only when `mounted` is true can you browse the published folder. Paths are relative to this project. Download to a new destination and keep the exact original. When authorized, edit a separate draft and use `save` only on entries with `editable: true`. A conflict means you must read the new original and reconcile your draft. Files are limited to 1 MiB for editing. Use `attach` for a live issue attachment that follows the current contents of this path. Moving the original breaks the link. Removing the link leaves the original intact. Use an upload when a frozen copy is required. A project working directory is not automatically published.

## Pinned files in a conversation

Pin a result when the user should be able to open a persistent preview from the conversation. The sidebar belongs to one issue or chat. A project provides the source for mounted files and context for the command.

```bash
multica project pin list <project> --issue <issue-id>
multica project pin publish <project> index.html chart.png notes.md --issue <issue-id>
multica project pin add <project> --label Draft --path paper/draft.pdf --issue <issue-id>
multica project pin update <project> --label Draft --attachment-id <attachment-id> --issue <issue-id>
multica project pin remove <project> --label Draft --issue <issue-id>
multica issue pin publish draft-v2.pdf --issue <issue-id> --label Draft
multica chat pin publish chart.png --chat <session-id>
multica chat pin list --chat <session-id>
multica chat pin link --chat <session-id>
```

All three command families support list, add, update, remove, publish and link. The project form accepts either `--issue` or `--chat` and checks that the conversation belongs to that project. The issue and chat forms also work without a project. In a managed run with a current conversation supplied by the daemon, omit the corresponding scope flag. Outside a run, or when using an older daemon, supply it explicitly.

Use a mounted path for a live project file, or an attachment already belonging to the selected conversation for a snapshot. `publish` uploads local files into the selected conversation and pins each by filename. Reuse filenames or, for a single file, use `--label` to replace the same tab. Different conversations may have the same label. Removing a pin leaves the file intact. Publish changed files only. If a batch stops, the completed prefix is printed and remains pinned. Retry a failed pin with `pin update` using the reported attachment ID and original scope and label.

The JSON result contains `link` for each published pin. Put the returned URL into the reply as a Markdown link, for example `[Open chart](LINK_FROM_JSON)` (replace the placeholder with the actual URL). Use `pin link` for the entire sidebar or `pin link --label Draft` for one selected tab. If the app URL is unavailable, the CLI returns an app-relative link such as `[Open pins](/my-workspace/issues/12345678-1234-1234-1234-123456789abc?pins=1)`. The app opens only the selected conversation and its Pin sidebar. Access still depends on the reader's conversation permissions.

Older project-level path pins cannot be attributed to any one conversation. Use `multica project pin legacy-list <project>` to recover their labels and paths, then explicitly `pin add` each desired path into the selected issue or chat. Legacy listing is read-only and may include attachment entries with their recovered `issue_id`. Existing attachment pins with known issue ownership are migrated to that issue.

## Core model

A project groups work and carries durable resources. A resource is not just display metadata; it is context later injected into task briefs and `.multica/project/resources.json`.

A project's `description` is also durable context: when an issue (or a quick-create task) is bound to a project, the project description is injected into the agent's brief under `## Project Context` and written to `.multica/project/resources.json` as `project_description`. Use it for project-wide rules/context that should apply to every task in the project.

Common resource types:

- `github_repo` — durable GitHub repo context, with `resource_ref.url`, optional checkout `ref`, and optional prompt-only `default_branch_hint`;
- `local_directory` — daemon-local path context, with `resource_ref.local_path`, `daemon_id`, optional label, and
  optional `execution_mode` (`in_place`, the default, or `worktree`).

## CLI

```bash
multica project list --output json
multica project get <project-id> --output json
multica project create --title "<title>" --repo <github-url> --output json
multica project create --title "<title>" --start-date 2026-03-01 --due-date 2026-03-31 --output json
multica project update <project-id> --title "<title>" --output json
multica project update <project-id> --due-date 2026-04-15 --output json
multica project update <project-id> --start-date "" --output json   # clear the start date
multica project status <project-id> in_progress --output json
multica project resource list <project-id> --output json
multica project resource add <project-id> --type github_repo --url <github-url> --output json
multica project resource add <project-id> --type github_repo --url <github-url> --ref <branch-or-sha> --output json
multica project resource add <project-id> --type local_directory --local-path <abs-path> --daemon-id <daemon-id> --output json
multica project resource add <project-id> --type local_directory --local-path <abs-path> --daemon-id <daemon-id> --execution-mode worktree --output json
multica project resource update <project-id> <resource-id> --execution-mode in_place --output json
multica project resource update <project-id> <resource-id> --url <new-github-url> --output json
multica project resource update <project-id> <resource-id> --ref <branch-or-sha> --output json
multica project resource remove <project-id> <resource-id> --output json
```

Project list and get show the current mode. Run `--dry-run` before changing it; the response includes `mode_mapping` entries with the action and skip reason. Development to Research creates one independent SUBSET node for each open top-level issue, while routine children inherit their nearest linked ancestor. Use `--include-closed` to include completed or cancelled issues as pending nodes. Research to Development retains nodes and verdicts and restores issue parents where they are unset. Use `--create-missing-issues` to give unlinked nodes backlog issues, excluding the automatic default root. Mode changes do not dispatch agents. Untouched imported issues appear in the bounded idle-node digest until post-conversion activity makes them eligible for individual stall notices.

`--execution-mode` decides how tasks share a `local_directory`. `in_place` (default) runs the agent in the user's
directory, one task at a time; a second task waits in `waiting_local_directory`. `worktree` gives each task its own
git worktree of that repo, so tasks run concurrently and each delivers its work as an `agent/<agent>/<task>` branch
in the user's repo instead of editing the working copy. `worktree` requires the path to be a git repository with at
least one commit; tasks fail with an explicit error otherwise. A follow-up run on the same issue resumes its
session in a fresh checkout, so earlier unmerged work is on that run's branch, not in the directory. The gate is the `local-worktree-v1` capability the
daemon advertises — not its version string — and it is checked twice: at save time, and again against the daemon that
claims each task, so a machine whose runtime cannot do worktrees gets its tasks cancelled rather than run in place.
Saving `worktree` is also refused (HTTP 422, code `daemon_version_unsupported`) while the daemon on that machine does
not advertise the capability — the fix is updating the Multica app there, then retrying. Pass an empty value to clear
it back to the default.

For `github_repo`, non-JSON `--ref` sets `resource_ref.ref`, the default checkout branch/tag/SHA for future tasks in that project. JSON `--ref '<json>'` remains the escape hatch for full payloads or resource types not covered by shortcuts.

`--start-date` / `--due-date` are optional calendar days (`YYYY-MM-DD`, like issue dates). On `project update`, pass an empty string (`--start-date ""`) to clear a date; an unset flag leaves it untouched.

## Follow issue progress

Use these commands as the current assignee of the node's linked issue. Workers whose own issue only inherits a node binding should ask that node's manager to manage follows or publish evidence from the node issue. A follow delivers completed, blocked and published milestone updates to eligible recipients in the in-app Inbox, even when the Progress panel is closed. Open the source link to check evidence before acting.

From receiving node B, run `multica project tree follow <project> <B-node-id> <A-node-id>` to follow source A. Both nodes must have linked issues and share a parent. Read the feed with `multica project tree progress <project> <B-node-id>` or open B’s **Progress** tab. The feed includes completed and blocked issue transitions and explicitly published milestones. To publish a milestone, use `multica project tree milestone <project> <A-node-id> <comment-id>` with an existing comment on A’s linked issue. Follow in the reverse direction separately if needed. Use `tree unfollow` with the same arguments to stop seeing updates from that source. In Development, open **Progress** in the receiving issue’s header to follow another issue in that project, and open **Progress** on the source issue to publish a milestone. Subscriptions belong to the linked issues in both modes. Progress does not launch a run. Continue work only when an explicit action authorizes it.
## Where coordination stopped

```bash
multica project coordination <project>                     # unresolved requests only
multica project coordination <project> --window 7d --all   # plus settled exchanges and runs
```

Read-only. It lists formal requests to a manager, the decisions about them, messages an agent posted from another conversation, and work it dispatched. Project Home shows the same data as a timeline and a topology.

- `state` is where an exchange stands. `undelivered`, `failed`, `cancelled` and `no_run` are stops a record proves. `no_response` is an inference: the run that read the request ended over 15 minutes ago and no decision, reply or newer decided request was found.
- `basis` is `recorded`, `inferred` or `incomplete`. For `inferred`, open the conversation before you act. An answer can exist in a place nothing records. For `incomplete`, conclude nothing.
- `truncated`, `restricted` or `summary.unknown` above 0 means records are cut off or hidden. An empty list is then not an all-clear.
- `message` and `dispatch` rows have the state `note`. They are never judged as unanswered, and an ordinary @mention without a stored source run is not listed.
- `waits` covers working directories, scheduled runs and queued compute jobs. Quota waits are not included.
- `cause_id` links an exchange to the one that led to it. Without it, do not assume a cause from the order in time.

To act on a stop, reply in the conversation it names. Check `multica issue runs <issue-id>` first, so you do not start work that is already queued.

## Research project tree

Use the project and node IDs returned by these commands. All output is JSON.

```bash
multica project tree list <project> --output json
multica project tree issues <project> --state idle,blocked
multica project tree create <project> --title "Proposition" --summary "What needs to be established"
multica project tree branch <project> <parent-node-id> --title "Explore an alternative"
multica project tree run <project> <node-id> --agent <agent-name-or-id>
multica project tree messages <project> <node-id|main>
multica project tree sync <project> <node-id> <message-id>
multica project tree conclude <project> <node-id> <proved|refuted> --evidence "<supporting result>"
multica project tree reopen <project> <node-id> [node-id...] --reason "<what remains>"
```

Every Research issue has one node. A direct link takes precedence, then the nearest linked ancestor in this project, then the original root. The first `tree create` can name the default root in place. Later calls create independent roots. They share the project manager and its Main Agent conversation.

Branch defaults to SUBSET for independent exploration. A SUBSET neither decides its parent nor inherits pruning from it. Choose AND, OR or REFUTATION explicitly for logical relationships. A conclusion that would prune pending or running logical branches is rejected and lists their IDs. Inspect the affected nodes and their agent and compute work before confirming an authorized prune with `--prune-open`.

Use `proved` or `refuted` only for evidence-backed scientific conclusions. Track experiments and other execution work with `multica issue create --parent <issue-id> ...` and mark the child issue `done` when delivered.

Prefer existing nodes and linked issue conversations, including proved or refuted nodes. For clarification, additional evidence, replication or execution compatible with the current verdict, continue in that node conversation or track separate execution in a sub-issue of its linked issue. If the same research question needs its verdict reconsidered, or a pruned question needs to resume, use `tree reopen`. Pass all affected IDs together. The batch succeeds or rolls back as a unit. Include concluded ancestors when withdrawing their verdicts too. A SUBSET under a concluded root can reopen independently. Pruned nodes can reopen when their logical route allows it; stale nodes cannot reopen.

Check `tree list` for `running` nodes and directly linked issues in the `in_progress` category. Reopening resets progress and records the prior verdict and optional reason in the node conversation. It preserves evidence and saved reports, leaves scheduling unchanged and starts no runs. Check active work before a separate authorized `tree run`. A new final report is saved when every root has a verdict again.

Create a new node only when the approved follow-up poses a genuinely distinct research question requiring its own verdict and no suitable node already exists. Under a proved or refuted root, use `multica project tree branch <project> <root-id> --relation SUBSET --title "Follow-up"` and run the new node with `run --agent`. It can have its own children and verdict. The original root verdict and final report remain intact. The project manager receives the follow-up verdict.

The agent assigned to a parent node manages that branch. Check evidence, coordinate children and update the parent summary with decisions, work IDs and the next review condition. A worker on an inherited issue can read its node without acquiring the parent role.

Only managers create nodes. Among agents, `tree create` is limited to the project manager, and `tree branch` to the project manager or a node manager: the agent assigned to the issue linked to the parent node or to one of its ancestors. Members are not restricted. Any other agent, such as a worker on a child issue, gets a 403 that names the node manager and the project manager. In that case, do not work around it. Post the proposed node (title, relation, the reason it needs its own verdict) on the node manager's node issue, mention that manager, and continue with the issue you own. The manager creates the node or declines.

A tree issue can report `stalled: true` with `stalled_reason` of `never_started`, `idle_without_handoff`, `compute_heartbeat_stale`, or `compute_callback_missed`. The server checks active runs and compute throughout the issue subtree before flagging ordinary inactivity. For a compute alert, inspect the job and the owner issue before starting another run. The project or branch manager receives a deduplicated system wake.

A node keeps the status `running` from its first run until its verdict, whether or not anyone works on it. `node_states` in `tree list` gives the current state of each open node, and `work_state` that of each open issue: `running` (an executing agent run or compute job on it or below it), `resource_waiting` (a scoped quota, runtime, Compute or other resource wait), `queued` (pending execution or ordinary retry), `idle` (open with no such work), `review`, `blocked`, and `backlog` for issues or `pending` for nodes not started. A node is `blocked` only when every open issue on it is. Use `multica project tree issues <project>` to list idle and blocked issues with their node, assignee and last run. `--state` selects other states and `--node` one node. `nodes_without_open_issues` lists open nodes that have nothing left to resume. Every five minutes the server checks for nodes, other than roots, idle for at least 15 minutes and lists them in the project manager's main conversation, which starts a manager run. It waits while the manager is working and for 15 minutes after its turn, skips paused and closed projects, and repeats a node still idle after 2 to 24 hours. Running, resource waiting and queued states take precedence in that order. Visible wait reasons are in `issue_activity[].resource_waits`. Resume or conclude the node, register a genuine resource wait, or set its issue to `blocked`, to stop the reminder.

Read `issue_activity` in `tree list` for issue status, parent, stage, comments, latest run, active task IDs and active compute jobs. An unfinished (queued, starting or running) compute job keeps its owner issue's node on the Active Front and in `live_runs` (with `job_id`) even after the submitting agent exits; the node counts once however many agents and jobs work on it. An empty Active Front can still mean a quiet worker past the activity window. Check both `active_task_ids` and `active_jobs` before dispatch. `this_run_task_id` marks your own execution (this run), which matches `MULTICA_TASK_ID`. Other active task IDs and active compute jobs are separate work. If either shows work in progress, identify that work and check its status. On a launch conflict refresh the tree before deciding what to do. Active jobs include progress when reported. Open a job from its node, Project Activity or the workspace status bar for details. Project Activity also shows jobs finished in the past 24 hours.

In Research, the Tree drawer and Swimlanes show compute queue time and running time below each node’s agent activity. Overlapping time counts once toward project elapsed time. Use the job details for individual durations. The chart uses the latest daemon reports, so a gap alone does not establish that a job stopped.

Create a sub-issue with `multica issue create --parent <issue-id>` when the parent directly links to a Research node or inherits a node from its ancestors. The new issue inherits that node. To start top-level Research work, use the tree. For an unlinked node, `run` creates the execution issue using the project’s default node manager. Workspace owners and admins set it with `multica project update <project> --default-node-manager <agent>`. Use `run --agent <agent>` to supply an explicit agent. To reuse an issue in the same project, pass `--issue <issue-id>` to `create`, `branch`, or `run`. Runs using an existing issue use its assigned agent. Workspace members and authenticated task agents can launch a node run when they can invoke that agent. For agent callers, delegation carries the originating member's authority. In a single-owner workspace, the server may also authorize automated Research runs without a human originator to delegate to the owner's private agents on the same configured local daemon. This preserves the original task attribution. Run results appear in the node conversation. Keep ordinary completion and internal review local. For a conclusion requiring an upper decision, move the node issue to in_review, mark it blocked when human action is required, or record an explicit escalation decision. Check the decision notice for the receiving issue and a queued, running, or acknowledged task before ending the turn. If delivery is pending or blocked, report the recovery owner and resume condition. Node replies and internal handoffs stay out of the personal Inbox.

The project Manager’s replies and proactive updates appear in the personal Inbox. Direct replies go to the member who asked. Proactive updates go to the member who assigned the Manager. Opening the notification takes the recipient to Main Agent in the project Tree. A Manager comment also appears in that conversation, so post it only once.

Use the two recent excerpts per source as background. Fetch more only when needed with `multica issue comment list <issue-id> --thread <comment-id> --tail 3 --compact --output json` or `multica project tree messages <project> <node-id|main> | jq '.[-6:]'`. Keep replies on the surface that requested them. On a manager or directly linked issue, consider what the user needs in chat. Lead with that update in the issue comment. It appears there automatically, so send it once.

Maintain durable corrections, preferences and decisions in the memory specified by the turn. Main Agent uses revisioned manager memory. Each directly linked node has a short shared note in its own issue metadata. Save only changed, shareable facts. Never copy private details or treat memory as permission to act.

Main Agent manages project issues from chat. A node manager manages its linked issue and all issues in its branch. Direct node questions reach the current agent assigned to the directly linked issue, even on a leaf or a proved, refuted, pruned or stale node. A follow-up joins that agent’s active node conversation. Without an assigned agent, the message stays in history. A leaf worker answers without gaining branch management authority. Answer in the same node. Discussion alone leaves the verdict and issue status intact. Answer informational questions directly when the session or excerpts suffice. Read memory, history or project state when a missing fact or management action requires it. Carry out management requests in the same turn, even when phrased as questions. Post decisions and worker instructions on the relevant issues and return the final answer once in chat.

For a resume request, check the linked issue and its active tasks and jobs. When stopped work is ready, reuse its directly linked open node with `run --issue`. For a concluded node, retain the verdict for compatible follow-up in its conversation or execution sub-issues, or reopen the same node when the verdict needs reconsideration. For an inherited issue, coordinate with its assignee on that issue and leave the parent running. Verify the resulting task ID. If work is already active, identify it. If blocked, give the owner and resume condition. Recording a plan in memory alone leaves execution pending.

Inspect the child evidence and continue the next authorized step. Use `conclude` only for a supported verdict. It can decide ancestor gates and cancel redundant runs. A failed attempt leaves a proposition open.

The Tree overview has a Proof and delivery section. For a claim, record each argument and all of its premises. An argument with an empty premise list can stand on its own after internal review. An assumption can be used while active. Each valid path shows its inherited conditions, and the claim passes internal review outright only when a path has no conditions. Withdrawing a review or refuting a premise reopens results whose valid paths are all lost. Record independent evidence to refute a claim. Use the manuscript or audit kind for delivery status. The `proofs` field in `multica project tree list <project> --output json` shows this review snapshot. The existing tree gates and `conclude` still govern scheduling.

The agent managing the node decides whether a saved agent reply matters across branches. Read `messages`, select that reply's ID, and use `sync` only when useful. Retrying shares the same entry in Main Agent history. Managers can read these entries with `multica project tree messages <project> main` on their next activation. Sync neither posts a decision on an issue nor dispatches a run. Never wait for a manual sync before continuing authorized work. Record decisions with evidence on the relevant parent, check existing runs, start the eligible successor once, and verify the intended worker's queued or running task with `multica issue runs <issue-id>`.

### Reorganizing the Research tree

Keep broad research questions as nodes and ordinary tasks as issues. Before an authorized change, use `multica project tree list <project>` to check both nodes, their children, gates and active work. Choose one operation and supply the full source UUID first and the full target UUID second. Both must belong to this project. The source cannot be the root. The target must be outside the source subtree.

```bash
multica project tree move <project> <source-node-id> <target-node-id> [--relation SUBSET|AND|OR|REFUTATION]
multica project tree merge <project> <source-node-id> <target-node-id>
multica project tree demote <project> <source-node-id> <target-node-id>
```

- Use `move` when the question belongs under a different parent. The subtree keeps its IDs. The new relation defaults to `SUBSET`. Only `move` accepts `--relation`.
- Use `merge` for duplicate questions. The target absorbs the source, including its history and children.
- Use `demote` for a task. The target must have a linked issue. The source’s existing issue becomes a child of that issue. If the source has none, the server creates an unassigned backlog issue. The result includes its `issue_id`. The source’s child nodes move to the target.

Each command changes the tree immediately, preserves evidence and starts no work. Check `action`, `node_id` and `target_id` in the JSON result. Refresh `tree list` to verify placement. After a merge or demotion, look up the retired source in `redirects` and use its `resolved_id` for future node commands. If the server refuses a change or the result is unclear, inspect the current tree and resolve the cause before retrying.

### Summary edits and Research reports

```bash
multica project tree summary <project> <node-id> --base-file ./original.md --file ./edited.md
multica project reports list <project>
multica project reports get <project> status 1
multica project reports create <project> status --base-version 0
multica project reports schedule <project> daily
```

Use the exact summary from `tree list` as the original, preserving trailing whitespace. Pane widths and node placement are browser controls.

Main Agent and branch managers must assess each reviewed result for the consensus pool. Check existing entries and their status first. Record reusable evidence once with its source and limitations. Keep tentative ideas in the node summary.

Compare verified progress with the latest project status report. When work reaches a milestone, rules out an approach or clears a significant blocker, write a progress report in the same turn. Update the relevant node summary with the change, evidence, open questions and next steps. If the root is open, save a `status` snapshot and verify its version. Skip routine activity and changes already covered by another manager or a scheduled report. Informational questions alone require no writes.

Read the timeline first. Each kind (`status` or `final`) has its own versions. Pass the latest version of that kind, or zero for its first snapshot. On conflict, read back the current state and reconcile before retrying. Compare two versions with `get`. Snapshots preserve recorded evidence and consensus. A proved or refuted root creates a final and stops scheduling. A manual final also requires a verdict.

Change a schedule only when authorized. Use `hourly`, `daily` or `weekly` with an open root, and `off` to stop. The default is off.

### Consensus pool

```bash
multica project consensus list <project>
multica project consensus get <project> <entity-id>
multica project consensus search <project> "boundary estimate" --type LEMMA --status valid --limit 5
multica project consensus create <project> --type LEMMA --source-node <node-id> --title "Boundary estimate" --summary "Evidence, assumptions and limits" --cite <other-node-id>
```

All workers and managers must check the current pool before starting or resuming Research work, including work on linked issues. The startup selection covers only some lemmas and dead ends. Use `list` and `get` to verify status, assumptions and source evidence. Cite entries by ID, flag conflicts and avoid stale claims. Retry a dead end only with new evidence that addresses its cause. Semantic search requires configured embeddings.

Save a reusable finding once as `ASSUMPTION`, `LEMMA`, `DEAD_END` or `ARTIFACT`. Repeat the optional `--cite` for additional supporting nodes. A pool entry does not decide a gate.

The Research **Reports** tab saves status snapshots on demand or hourly, daily or weekly. When every root is proved or refuted, Multica saves a final report and stops the schedule. Include the supporting evidence when concluding a node. A new version preserves earlier snapshots and does not change the verdict.

## Project manager (workspace owner/admin; memory also the manager agent)

```bash
multica project manager set <project> <agent>
multica project get <project> --output table
multica project manager memory get <project>
multica project manager memory put <project> --body-file ./plan.md --expected-revision 0 --note "why"
multica project manager memory get <project> --revision 1
multica project manager memory history <project> [--limit 50] [--before <revision>]
multica project manager clear <project>
```

`manager_agent_id` is independent of the project lead, issue assignees, and squads; assigning or replacing it leaves work issue assignees intact. The project creates one dedicated manager issue (`manager_issue_id`), accessible from the project’s Manager panel. Its comments, execution history and revisioned memory carry coordination across fresh runs. Replacement reassigns that same issue. Removal parks it and leaves its log and memory available. Assignment records the assigning member as accountable for the manager's automatic runs. Removing or replacing the manager keeps the memory; archiving the manager agent clears the assignment.

Memory is one per-project UTF-8 document (up to 64 KiB per revision) with immutable numbered revisions. Each revision records the editor (`editor_type` member/agent, `editor_id`), an optional note (up to 500 characters), and its time; `memory history` lists them newest first. It starts at revision `0`; pass the latest revision as `--expected-revision`. On a 409 conflict, re-read, merge, and write again. Do not store credentials in the document.

Access: workspace owners/admins, plus the project's current manager agent when its task runs on that same project’s manager issue. The same agent managing another project, any other agent, and the manager's ordinary issue runs get 403.

Development projects are flat: every issue in the project, sub-issues included, wakes the manager when it enters review, is blocked, or is completed without passing through review. Accepting an issue that was already delivered for review does not wake the manager again. A run that ends without one of those statuses (a comment-only answer, a run that stops in progress, a final failure) also reaches the manager. While a manager is assigned, parent issues are not woken for their sub-issues. In Research, child conclusions go to the parent node. If the parent node's manager cannot be resumed (no agent assignee, archived, no runtime, or the author cannot launch it), the manager receives the decision with the reason. An issue on a current node requests review when it enters the in_review, blocked or done category, and when a run on it ends without one. A node’s backing issue reports to its parent node manager. Other issues report to their own node manager. Main Agent receives the delivery when there is no eligible node manager, and the delivery states why (for example, node issue in backlog). Each root verdict wakes the shared project manager to review that root. For open nodes, a delegated run that returns a substantive reply also requests review from the project or direct parent manager who launched it. A verdict on the parent does not prevent this review. Inspect the source run with `multica issue runs <issue-id> --output json`, including partial results and blockers. Check active work before dispatching a successor. A review turn leaves the parent verdict and report intact. Manager actions never wake the same manager automatically.

Manager runs receive the project identity and current trigger and reuse the issue session when it is available and safe to resume. Fetch memory with `memory get` when coordination needs it. Read workspace guidance, project Home and resources on demand. Before saving, rewrite it as a compact snapshot of the current goal, dependencies, decisions, blockers, next actions and links to source evidence. The manager can save up to 4 KiB per revision. Compact oversized memory after reading it, even if the project state is unchanged.

Manager activations load operating instructions separately from the trigger and memory. Check the evidence and take an authorized next action on the work issue when one is ready. Verify the intended worker's queued or running execution with `multica issue runs <issue-id>` before reporting dispatch; a successful assignment or status write alone is not proof. If dispatch is not appropriate, report the existing owner/run, the blocker and its resume condition, or why the work can stop. The policy does not change permissions or enqueue rules.

Project and node managers should choose a worker by capability and task domain first. Use the dispatch view to read each accessible agent’s description and compare workload, outcomes and allowance among suitable candidates. If a specialized worker’s fit is unclear, inspect the agent or ask before assigning.

```bash
multica agent dispatch [--days 7] [--recent 5] [--output table|json]
```

It is read-only and scoped to the current workspace. For each agent you can see it lists the agent description, active runs, completed, failed and cancelled runs in the window, the distinct issues those runs touched (`completed_issues`, `failed_issues`) and `finished_issues`: issues with a completed run whose status is now done or in_review. Retries and repeated comments on one issue add runs, not issues. `allowance.sources` names the quota reading the agent's runtime provider draws on, with the tightest metered window and its reset time. `shared_allowance` groups agents on one account, so count that allowance once. A status of `unknown`, `stale`, `unavailable`, `missing`, `unconfigured` or `unmapped` means the allowance is unknown, neither full nor exhausted; `unknown` is an account that was read but whose metered windows carry no remaining value. Only `available` with `tightest.remaining` 0 means exhausted. Antigravity agents get one source per agy model group, each with its five-hour and weekly windows; a reset time agy does not report stays null. A group the latest agy reading left out keeps its earlier values as `stale` with that earlier `read_at`; `incomplete: true` and `error` name a missing window or value, here and in `shared_allowance`. The quota is the same reading the status bar shows: the bridge and optional gateway adapters are server-wide, Antigravity from this workspace's daemon reports. Assign with `multica issue assign` or `multica issue update` as usual; the view never assigns.

## Referring to a project in a comment

A project has no `MUL-123`-style identifier, so writing its title as prose
produces dead text — there is nothing for the reader's client to autolink. Use
the mention-link form instead, with the project UUID from
`multica project list --output json`:

    [Roadmap](mention://project/<project-id>)

Every client makes it navigable, with different presentation: web and desktop
render a chip carrying the project's icon and current title, while mobile
renders an ordinary link that opens the project on tap. Unlike `@agent` /
`@squad`, it is a pure link: `util.MentionRe` does not even include `project`,
so it enqueues nothing and notifies nobody — the same no-side-effect contract
as an `issue` mention.

Prefer this form over pasting the project's URL. Web and desktop do unfurl a
bare in-app project URL into that same chip, but mobile does not — there a
pasted URL is handed to the system browser and takes the reader out of the app.

## When to add a resource

Add/update a project resource when the user asks for durable project context: "把这个 GitHub repo 绑到项目上", "以后都用这个 repo", "agent 总是拿不到这个项目的仓库", or "这个项目要在我的本地目录里跑".

Project resources are durable and affect future tasks. `multica repo checkout`
is task-local checkout state.

## Debugging wrong context

1. `multica project get <project-id> --output json`.
2. `multica project resource list <project-id> --output json`.
3. Check `github_repo.resource_ref.url`, optional `ref`, `default_branch_hint`, and `local_directory.resource_ref.daemon_id`.
4. Updating resources is a durable mutation. After an update, listing the
   resource is the verification path.
5. If resources match the expected task context, inspect runtime/repo checkout
   path next.

## Side effects

Project create/update/delete/status and project resource add/update/remove mutate durable workspace state and affect future tasks. Ask before changing `local_directory` unless the user explicitly requested that exact local path.

More source-backed details: `references/projects-and-resources-source-map.md`.
