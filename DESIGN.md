# Design

## Source of truth
- Status: Active for task terminal and scheduled agent inputs; existing application conventions remain authoritative elsewhere.
- Last refreshed: 2026-10-29
- Primary product surfaces: Web and desktop task terminal dialogs.
- Evidence reviewed: CLAUDE.md; packages/ui/styles/tokens.css; packages/ui/components/ui/dialog.tsx; packages/views/common/task-transcript/agent-transcript-dialog.tsx.

## Brand
Quiet, compact work surfaces. Avoid a separate pure-black terminal skin.

## Product goals
Open the existing agent session immediately, observe progress, and type directly. Preserve the session when closing the dialog.

## Personas and jobs
Workspace members monitoring and steering active agent tasks from the browser.

## Information architecture
Terminal action lives beside the running task transcript action and in its header. Dialog hierarchy: agent/title, task context and reconnect, terminal canvas, connection feedback.

## Design principles
Reuse Multica components and semantic tokens. One connection mode with input enabled. Theme changes must not reconnect or restart the agent.

## Visual language
Use surface-raised/foreground tokens for the terminal canvas and text, foreground for cursor, accent/accent-foreground for selection. Use border, radius and body/caption typography from the app. Preserve CLI-emitted ANSI colors.

## Components
Reuse Dialog, DialogTitle, Button and existing terminal icon. xterm owns terminal rendering; UI tokens own its base palette. Reconnect is a compact refresh icon shown only during an interruption.

## Accessibility
Keep accessible dialog title, terminal label, connection status and error alert. Keyboard input goes directly to the terminal. One-finger vertical swipes across the canvas browse host history on touchscreens, without dragging a small scrollbar or sending terminal input. Keep tap-to-type and native pinch zoom. Wheel/trackpad gestures browse host history when the provider has not requested mouse input; preserve provider mouse protocols. Each browser owns its scroll position. Typing returns to live output. Retain visible cursor and native dialog focus behavior.

## Responsive behavior
Dialog fits the viewport with a flexible terminal canvas. Resize the existing pane to fit without creating a new session.

## Interaction states
Connecting, connected, automatically reconnecting with capped exponential backoff, and unavailable with a specific error. Keep the terminal canvas mounted across reconnects; each transport uses a fresh ticket. Stop automatic retries for ended/headless tasks or permission failures. Hide the refresh icon while connected. No read-only/control toggle.

## Content voice
Short, direct labels; explain that closing keeps the agent running.

## Implementation constraints
Shared React component in packages/views. No new theme system; resolve CSS tokens to RGB for xterm and observe theme changes. Keep authorization and audit on the existing server path. Validate input, reconnect, resize and light/dark changes in a real browser fixture.

## Open questions
None for this change. User confirmed the terminal canvas color is the main visual concern.

## Issue dependency graph (DEMO1-1103, DEMO1-1107)

- Surfaces: the Issues tab of Project Detail and the workspace-wide Issues page. Both need a complete snapshot so edges never end at an unloaded page: a project's issues, or every workspace issue (paged 100 at a time up to 10k, cached under the project-array prefix so realtime patches reach it). My Issues and actor panels stay paged list/table views.
- Job: answer “what must happen before this issue?” without conflating prerequisites with hierarchy. The graph renders three named edge types: explicit dependency (`depends_on` or `td.depends_on` metadata), automatic stage barrier between consecutive sibling stages, and dashed parent hierarchy.
- Layout: a live force simulation in Obsidian's grammar (velocity Verlet with a cooling `alpha`, as in d3-force): a center pull, many-body repulsion with collision, and spring links. Above 220 nodes repulsion uses a Barnes–Hut quadtree and collision a uniform grid, so a workspace-sized graph stays at frame rate. Nodes, edges and labels are drawn on one `<canvas>` per frame, as Obsidian draws its graph; React re-renders only when the node set, hover or drag changes. (Moving 766 positioned links per frame cost ~30 ms of style recalculation; the canvas costs well under a frame.)
- Nodes are compact issue links whose circle size reflects relationship degree and whose color reflects status. Labels fade in past a zoom threshold and always show on hover or focus. Existing issue filters narrow the graph.
- Settings panel (Obsidian's Filters / Display / Forces): search, show completed, show orphans; arrows, label zoom threshold, node size, link thickness; center, repel, link strength, link distance. Settings persist per browser; the search box does not.
- Interaction: grabbing a node pins it under the pointer at its grab offset and warms the field at once (alpha target 0.3), so linked nodes are pulled along while it moves; the dragged node and its neighbourhood stay highlighted; release unpins it, carries the pointer's last ~80 ms of motion as a short fling, and lets the field cool. Wheel or buttons zoom around the pointer, dragging empty canvas pans, clicking opens the issue, and reset fits the live bounding box. Reduced motion settles instantly and drags without a simulation.
- Accessibility: a visually hidden list of real issue links follows the canvas; focusing one rings and lights its node and pans it into view, and Enter opens it. Plain click opens an issue, Cmd/Ctrl-click and middle click open it in a background tab. Textual edge labels in the legend, and a live textual warning for cyclic relationships. Color is never the only distinction: hierarchy is dashed and every edge type is named.
- Validation: pure graph-model tests cover metadata parsing, stage barriers, hierarchy, edge precedence, unknown references, and cycles; physics tests cover settling, drag pinning, settings normalisation and the Barnes–Hut path on an 880-node field; views and core typecheck cover the surface integration.

## Scheduled agent inputs (DEMO1-463)

- Primary surfaces: issue/reply/comment-edit composers and the issue description/create editor. Evidence: `comment-trigger-chips.tsx`, `use-comment-trigger-preview.ts`, `create-issue.tsx`, existing issue trigger preview endpoint.
- Job: name an agent and time in the same input, then verify the deferred recipient before sending. Syntax: select an existing agent mention, then append `#+5h` or a timezone-qualified `#2026-11-01T09:00:00-08:00`. Each mention can have its own schedule.
- Reuse existing recipient chips, semantic text tokens, clock icon, and locale copy. Show the local date/time with timezone and preserve an accessible error for malformed/past schedules. Scheduled recipients must never say “starts now.” Multi-recipient details show each deadline.
- The comment is visible immediately; only agent dispatch is delayed. Never merge a delayed comment into a current run. Editing/deleting a pending comment replaces/cancels its scheduled task; ordinary issue text autosaves retain existing deadlines.
- No new modal or separate navigation. Keep suppression controls for comment recipients. The create-description schedule overrides implicit assignee dispatch; explicit mention permissions still apply.
- Validate parser and persistence semantics, preview parity, UI text/keyboard controls, and a real browser fixture.

## Shared Research Chat (DEMO1-3658)

DEMO1-2609 moves Multica from issue-centric navigation to a tree of research work. Use the Chat-first interaction from DEMO1-3621 to give each Research target one visible conversation, accessible from its project or the Manager issue. This is a proposed integration contract, reviewed against source at `8e93d6fc`.

### Entry points and layout

| Entry point | Current behavior and evidence | Proposed behavior |
| --- | --- | --- |
| Research project URL, `?view=tree&node=<id>`, and legacy `?view=tree&chat=main` | Research defaults to Tree. Tree owns node focus and mounts a conversation plus an `IssueDetail activityOnly` log. `project-detail.tsx`, `project-tree.tsx` | Keep the Tree default, canvas, filters and node links. The conversation pane mounts the shared Chat for the selected node or Main Agent. Manager shortcuts select Main Agent and retain a return path to the selected node. |
| Research `?view=chat` and `?view=chat&node=<id>` | `ProjectDetail` maps both to `ProjectTree` in chat-only mode, which hides the extra issue pane. | Render the same shared Chat in the larger space. Keep the URL and node scope. Open Tree returns to the current node. |
| Research Manager property, floating Manager action, and Manager log link | The Tree has its own Manager switch. Other tabs open a sheet containing `IssueDetail activityOnly`, with a separate comment composer. `project-manager-section.tsx`, `project-detail.tsx`, `project-tree.tsx` | Tree selects Main Agent in place. Other Research tabs navigate to project Chat, preserving the source tab in browser/desktop history. The Manager issue link can still open its direct URL. |
| Current Manager issue URL from the project, lists, inbox or bookmarks, including `#comment-…` | DEMO1-3621 opens the issue conversation and side panel. `IssueProjectConversation` can show an expandable project preview above the issue conversation. `issue-detail-route.tsx`, `issue-detail.tsx`, `project-linked-conversation.tsx` | Keep the issue URL and hash. Once project and issue are validated, the shared issue detail entry renders the Main Agent conversation as its body and retains the issue side panel. Use the existing comment landing behavior for cold and in-app links, including replies. Apply the shared selection at the issue detail boundary so inbox and platform routes agree. Ordinary issues, historical or invalid bindings, and Development projects follow their existing issue path. |

Keep the active target visible above the transcript. The latest messages sit immediately above the docked composer. Put project/issue context and controls behind one labeled side-panel toggle, using a sheet at compact widths. Preserve keyboard access, focus return, a single accessible message log, retry feedback, and Jump to latest. The Tree retains canvas selection, Overview, Consensus, Logs, branch and reorganize actions, and links to swimlanes and the backing issue. A stale or foreign node shows an unavailable state and a way back to the tree.

### Identity, actions and permissions

- Resolve Main Agent from the current Research project's `manager_issue_id` and `manager_agent_id`. Validate workspace, project and exact issue identity before mounting issue queries or controls. A node uses only its own direct issue for comments and live runs. Inherited work stays accessible as context. Scope drafts and pending sends by workspace, project and target, with issue-reply drafts keyed to their issue and parent. Reuse the server task preparation and manager claim paths, which own runtime selection, session continuity and memory. Opening or switching views issues no create, claim, or resume request.
- `SetProjectManager` keeps the established manager issue on replacement or removal and cancels outstanding tasks for the previous assignment. Re-resolve the recipient on assignment events. Protect pending drafts across that change and require an explicit resend decision after an assignment conflict. Without an assignee, Main still accepts a project message under existing rules and shows the unassigned receipt. Project history remains available without an issue.
- Default Send from either Main entry point uses `useSteerProject` and one `POST /projects/:id/steer` with a null node and stable `message_id`. Node Send supplies the selected node ID. Reuse the same ID after a timeout or double submit. `CreatePropositionMessage` transactionally stores the message and interventions, then replays the existing row for a matching retry. The server routes to the existing active recipient or starts the eligible idle agent. Preserve existing Main-to-Front delivery for eligible workers and the queued, steered and unassigned feedback. Refresh or reconnect only rehydrates state.
- Keep explicit **Add issue comment** and **Reply on issue** actions on the validated backing issue. Each opens the existing issue editor in place of the default composer or in a focused dialog and uses only the issue comment endpoint. Preserve attachments, mention previews, suppression, edit/delete, resolve and reactions subject to existing rules. Label actions that can notify or invoke agents. Reading history, opening context and inspecting logs are reads. Assignment, memory save, subscription changes, terminal input, and research launch/steer remain explicit actions under their existing contracts.
- Reuse the issue sidebar and action components for status, assignee, description, issue properties, attachments, sub-issues, subscriptions, run history, and task transcript/terminal access. Move Project Compute Activity and manager memory controls into context. `IssueDetail activityOnly` currently supplies the second composer, run dock and subscription controls. Retire that instance in Research only after each action has a reachable replacement. The server keeps workspace membership and agent invocation checks. Manager assignment and human memory access require owner/admin. Agent memory is scoped to the current manager's own project task. Check both UI visibility and direct API responses.

### Transcript, history and live updates

1. Extract the DEMO1-3621 conversation layout and scroll behavior around `useConversationScroll`, `LoadPreviousBar`, the existing comment actions and the issue context controls. Extend the Research row model from `ProjectChatMessages` and `ProjectConversationHistory`. Mount one transcript and one live-run projection per active target. Remove the expandable second copy of the Main transcript from the validated Manager issue path.
2. Add opt-in bounded cursor paging to Research `GET /projects/:id/messages` for the shared UI. Keep the existing array response and full-history semantics for the CLI and other unpaged callers. Use a deterministic `(created_at, id)` cursor and workspace/project/node validation for every page. Use the existing issue history API for the backing issue. Load the newest page of each source (start with the issue Chat window of 60), then display the newest contiguous merged window oldest-to-newest, anchored at the bottom. With a source still truncated, retain its oldest fetched boundary and buffer older rows from the other source so they cannot hide a gap. Load earlier by expanding buffered rows and fetching whichever source bounds that window. Keep each cursor and retry state independent. Preserve the first visible row on prepend and report end-of-history only when both sources and the buffer are exhausted. For old comment links, reuse issue landing and load the corresponding project history range as needed. The current `ListNodeMessages` SQL has no limit. The existing display window alone leaves that fetch unbounded.
3. Merge by source-qualified stable IDs and deterministic time ordering. Keep original comment IDs as anchors, threaded reply context, and source-node provenance. Deduplicate the same ID across REST, live updates and optimistic pending rows. Preserve distinct records with identical text. Any existing two-record representation of one delivery needs an explicit server correlation before collapsing its rows, and both deep-link identities must still resolve.
4. Reuse the existing workspace realtime subscriptions for `node.message.created`, issue comment/activity and task events, and the tree scope subscription. Update the scoped React Query cache, reconcile the head after reconnect, and retain older pages and newer live rows even when a stale fetch finishes. Auto-follow only when already at the latest position or after an explicit send. Validate that switching scopes during a send or reconnect never places a row, stream, or draft in another target.

### Implementation sequence and acceptance

First implement bounded read adapters and the combined history model. Then extract the common Chat layout and move controls into its context. Switch both Research entry points together once their action and permission checks pass. Keep the issue and project URLs intact. Verify in a disposable web/desktop environment with seeded histories and fake workers.

| Criterion | Baseline evidence | Evidence still required and next owner | Contribution to DEMO1-2609 |
| --- | --- | --- | --- |
| Links, role and session | `ProjectDetail` resolves query params in shared web/desktop code. `preparePropositionChat` and `resolveProjectManagerClaim` bind actions to the existing issue and current agent. DEMO1-3621 recorded local web/desktop issue-link smoke. | Frontend implementer runs route tests and extends `e2e/issue-chat-view.spec.ts` and `e2e/project-tree-linked-conversation.spec.ts`. Exercise project, Tree/Chat, Manager launchers, direct issue, inbox, cold and in-app hash, reload and back. Compare manager issue and target agent IDs and provider resume identity across entries. Exercise replacement, removal and an active run. | Gives the tree a stable conversation address and keeps issue bookmarks usable. |
| One send and explicit issue actions | `CreatePropositionMessage`, `useSteerProject`, and `project_manager_wake.go` expose the transactional send, retry and mode-specific delivery paths. `IssueDetail` currently uses a different comment path. | API implementer runs `TestPropositionSteerRuntimeRouting`, `TestPropositionProviderReplyDelivery` and the Manager listener suite. Capture POSTs and count persisted messages and manager run/intervention receipts for idle, active, timeout/retry and concurrent same-ID sends. Expect one durable effect per logical send and zero wakes on reads. Verify normal research completion delivery and explicit issue comments through their existing routes. | Gives Main Agent one input path and preserves node-to-parent delivery. |
| Bounded history and live updates | `useTimelineHistory`, `useConversationScroll`, and `use-realtime-sync.ts` supply issue paging, scroll and scoped updates. Project message fetch is unbounded today. | History implementer seeds more than two pages of each source, including equal times and one sparse source. Capture bounded initial GETs, then page with a delayed response while a message and a deletion arrive. Assert a stable anchor, contiguous ordering, no duplicate or missed IDs or cursors, one task stream, and no sibling cache bleed. Verify reconnect and jump-to-latest in both entries. | Keeps active tree work responsive as conversation history grows. |
| Research context, controls and permissions | `ProjectTreeConversation`, `ProjectManagerProperty`, and `IssueDetail` expose the existing controls. `propositionScope` and manager memory handlers enforce membership and role. | Integration implementer checks owner/admin, ordinary member, invoke-restricted member, current manager and foreign workspace. Run manager permission/runtime tests and UI tests for control reachability, compact Tree navigation, stale/foreign nodes and Development fallback. Check issue actions, memory, compute, transcripts and terminal against baseline with representative fixtures. | Preserves the tree as the context for decisions while keeping oversight and permissions intact. |

Review decision for the parent owner: approve using the current Manager issue URL as an alternate entry into Main Agent Chat, with the existing issue controls in context. Implementation and its runtime evidence follow review.
