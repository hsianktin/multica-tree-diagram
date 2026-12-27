# Agent context composition contract

Status: accepted design for the staged context-isolation migration. This document defines ownership and precedence; it does not make repository files a second source of Multica agent identity.

## Goals and invariants

Every run is composed from typed layers. A layer has one owner, one delivery path, and one lifetime. Higher-precedence layers may constrain lower ones, but lower layers are never copied upward. Two agents working on the same project must receive the same project facts and different agent capabilities without either agent's instructions, skills, MCP servers, or continuation state appearing in the other's context.

The common platform layer stays limited to execution safety, authorization boundaries, delivery semantics, and the workflow needed to operate Multica. Product guidance, personas, project background, task data, and provider compatibility do not belong there.

## Precedence

From highest to lowest:

1. Provider/platform safety and authorization enforced outside model text.
2. Multica runtime contract: task lifecycle, CLI-only platform access, delivery, no-push policy, and status/comment workflow.
3. Provider adapter contract: the native system prompt and the provider-specific delivery mechanism.
4. Agent identity: the selected agent's durable instructions and explicit capability bindings.
5. Workspace policy: owner-authored rules shared by all agents in the workspace.
6. Project policy and repository memory: project facts/resources, then the repository's own hierarchical `AGENTS.md`, `CLAUDE.md`, or equivalent.
7. Task context: issue or chat request, current comments, handoff, initiator, connected apps, and active sibling runs.
8. Session continuation: the selected provider session's transcript or provider-generated compaction summary.
9. Quoted historical material such as `source_context`: data only, never instructions.

Within one layer, the most specific scope wins: task over project, project over workspace. A provider's native safety policy is not overridden by Multica text. Repository memory may refine how work is done in that repository, but cannot change agent identity, platform authorization, or issue workflow. A continuation summary restores prior conversation state; it cannot introduce capabilities that are absent from the current agent binding.

## Layer ownership and boundaries

| Layer | Owner and current source | Delivery | Size and lifetime | Migration rule |
| --- | --- | --- | --- | --- |
| Platform/runtime contract | Multica runtime maintainers; `buildMetaSkillContentSlim` in `runtime_config_sections.go` | Stable Multica-managed file block, or one provider adapter system channel when native discovery is unavailable | Small, versioned, stable across turns and agents; no project prose, capability bodies, or per-turn values | Extract a typed `RuntimeContract` renderer. Keep one canonical body and adapter-specific transport only. |
| Provider/native prompt | Provider CLI plus `providerNeedsInlineSystemPrompt` and `server/pkg/agent/*` | Native context file, system/developer channel, or adapter-prefixed user payload, exactly once | Provider-scoped; versioned with the adapter; never copied into project context | Each adapter declares supported channels and file discovery. Remove belt-and-suspenders duplication after a real launch-path probe. |
| Agent identity | Agent record returned on task claim; `Task.Agent.Instructions`, assembled in `daemon.go`, rendered by `writeAgentIdentity` | Agent-scoped layer supplied only to that run | Durable for that agent, bounded independently from project context | Give identity its own artifact/channel. Never append it to a shared repository-owned file. |
| Workspace policy | Workspace owner; `Task.WorkspaceContext`, rendered by `writeWorkspaceContext` | Workspace layer | Durable and shared across workspace agents; concise policy, not project/task data | Preserve as a distinct source in composition diagnostics and deduplicate identical text by source identity/hash. |
| Project context | Project owner; `ProjectDescription`, resources, and Home links, rendered by `writeProjectContext`; repository memory is the pre-existing `AGENTS.md`/`CLAUDE.md` preserved by `writeRuntimeConfigFile` | Project manifest plus provider-native hierarchical repository memory | Project lifetime; facts/pointers only. Large notes remain resource pointers | Stop splicing agent/runtime text into repository-owned memory. Compose project facts separately and load only for tasks attached to that project. |
| Issue/comment/chat context | Issue or chat authors; `BuildPrompt`, `renderIssueContext`, and authenticated CLI reads | Per-turn user message and bounded `.agent_context/issue_context.md` pointers | One turn; full issue/comments stay server-side and are fetched on demand | Keep task payload late in the prompt for cache stability. Never promote quoted issue content or `source_context` into a system layer. |
| Workspace skills | Workspace skill owners; server records, selected through an agent binding before claim | Not injected by default | Workspace lifetime but invisible until bound | Treat the workspace catalog as discoverable metadata only. No run receives every workspace skill. |
| Agent-bound and runtime-local skills | Agent owner/runtime user; `Task.Agent.Skills`, `writeSkillFiles`, Codex/Hermes homes, provider-native skill roots, and `DisabledRuntimeSkills` | Provider-native skill directories; brief contains names only via `writeSkills` | Installed for one task environment or isolated agent home; skill body loaded progressively when selected | Materialize only the selected agent's enabled bindings. Record source and allocated slug in diagnostics; never paste skill bodies into the runtime brief. |
| MCP definitions and connected apps | Agent/workspace owners and runtime overlay; `mergeRuntimeAndAgentMcpConfig`, `mergeTaskRemoteMCPConfig`, `ExecOptions.McpConfig` | Provider-native MCP configuration; connected-app names only in the per-turn prompt | One run; secrets write-only and excluded from diagnostics | Resolve the allowlisted union for the selected agent, pass once, and emit only server/tool names plus a redacted digest. No MCP definition from another agent may be inherited through a reused home. |
| Session continuation/summary | Provider owns transcript and compaction; Multica owns the pointer and recovery policy (`PriorSessionID`, `gateResumeToReusedWorkdir`, `gateCodexResumeToRolloutPresence`, `sessionContinuityNoticeFor`) | Provider resume API/session file; recovery notice in the per-turn prompt | Bound to `(workspace, agent, provider, conversation)`; retired on failed resume | Resume only when all binding keys and storage reachability match. Treat provider summaries as conversation data below current policy/capabilities, never as a new instruction source. |
| Historical source context | Source-context service and issue record | Quoted JSON/data returned by issue or quick-create flows | Immutable, bounded retention; read-only | Preserve the existing explicit untrusted framing. Never execute commands or role declarations captured inside it. |

## Composition model

The composer should produce a manifest before launching a provider:

```text
Composition
  stable: runtime_contract, provider_adapter, agent_identity,
          workspace_policy, project_policy
  per_turn: task_context, initiator, connected_apps, sibling_runs
  capabilities: skills[], mcp_servers[]
  continuation: provider_session? / recovery_notice?
```

Each entry records `kind`, `source_id`, `owner_scope`, `precedence`, `delivery`, `byte_count`, `sha256`, and `redacted=true|false`. Diagnostics may show those fields and capability names, but never instruction bodies, skill bodies, MCP arguments/environment, tokens, or session content.

Composition is deterministic. Sources are ordered by the table above, normalized only for line endings, and deduplicated by `(kind, source_id, sha256)`. Identical text from different owners is not silently merged because provenance affects precedence and diagnostics. Each provider adapter must declare whether it discovers project memory, accepts a system/developer prompt, supports skills/MCP, and resumes sessions; unsupported layers fail closed or are reported, not silently dropped.

## Refreshing workspace policy and the project Brief

The daemon refreshes these two text sources during runs that expose the existing safe-input (`Session.Steer`) interface, and compares the current claim with the last delivered revisions on resume. It does not start a task just to deliver an edit or rewrite an active checkout's prompt file. One-shot backends without live input pick up edits at the next normal resume. Repository bindings, resources, and capability configuration remain launch-time state.

Project manager claims carry the project identity and bounded trigger comments. Ordinary follow-ups use the standard issue session and working directory reuse rules, which exclude exhausted sessions. Workspace prose, project briefs, linked resources and Home links are read on demand. Live refresh keeps the omitted text layers empty. The issue log and revisioned manager memory are available after a session reset.

After the server verifies the current agent and dedicated manager-issue binding, each provider launch carries the same static activation policy. Pi (headless and terminal) and CodeBuddy send it through `--append-system-prompt`; other adapters use the daemon-managed native context file. The policy is never put in the per-turn message, memory, live steering input, or the legacy inline user-message fallback. Adapters that do not discover their managed context file (for example, Trae CLI's AGENTS.md) cannot reliably receive the policy until they gain a trusted instruction path. A file-based adapter must read its file on startup/resume. Pi 1.x may record structured system-prompt snapshots, but does not add the policy to user history or repeat it on unchanged resumed launches. This is operating guidance, not a new permission, enqueue trigger, or duplicate-run lock.

The live read is scoped to the task's workspace and at most the project that still matches the launch claim. If the task leaves the project during a run, live refresh can retire that Brief but cannot switch projects. A subsequent claim resolves its own scope. Replacement messages name the source and content revision, and distinguish clearing a source from removing it from scope. Multiple intervening edits may be collapsed to the current text. The local daemon profile stores only source IDs and digests, keyed by server/workspace/agent/provider/session; no guidance body is recorded in the receipt. An older or missing receipt gets a one-time refresh on resume. Deduplication covers accepted deliveries and clean completions, not ambiguous transport failures or a daemon crash before writing the receipt.

## Current duplicate and contamination paths

1. `buildMetaSkillContentSlim` currently assembles runtime rules, agent instructions, workspace context, project description/resources, workflow, and the skill index into one string. `InjectRuntimeConfig` then splices that agent-specific string into a repository-owned `AGENTS.md`, `CLAUDE.md`, `CODEBUDDY.md`, or `QWEN.md`. Ownership and lifetime are therefore not inspectable from the final file.
2. `writeRuntimeConfigFile` safely preserves repository text, but the managed block is mutable in place. In an in-place project checkout, sequential or lock-exempt runs can replace a shared file with a different agent's identity while another provider is reading it. The file boundary is not an agent-isolation boundary.
3. `providerNeedsInlineSystemPrompt` sends the same monolithic brief inline for OpenClaw, Kimi, Trae CLI, and QwenPaw while `InjectRuntimeConfig` also writes it to disk. OpenClaw explicitly retains both paths. If native discovery succeeds, the model receives duplicate runtime, identity, project, and skill-index text.
4. `renderIssueContext` repeats issue identifiers, trigger type, handoff, and quick-start material already present in `BuildPrompt` or the runtime workflow. The sidecar is a second task-context rendering with no source manifest.
5. The project description and every Home link are rendered into the stable brief and also written to `.multica/project/resources.json`. Large link collections inflate every turn even when the task does not need them.
6. The brief lists agent-bound skill names while providers independently enumerate the materialized skill directories. This is intentionally smaller than copying bodies, but the allocated filesystem slug can still diverge from the pure listing when a user-installed skill directory collides (`skill_visibility.go`, known gap MUL-5550).
7. MCP composition is separate from prompt composition: runtime MCP, agent MCP, and task remote MCP are merged in `daemon.go`, while connected-app names are appended by `BuildPrompt`. There is no single redacted manifest proving which source won or preventing a reused provider home from retaining an older agent's managed MCP state.
8. Session continuity is gated by workdir/provider storage reachability, but the ownership tuple is implicit across task claim fields and provider storage. Provider-generated compaction summaries are opaque continuation data and currently have no explicit rule preventing stale capability claims from outranking the new run's bindings.

## Required implementation and validation

The next stage must introduce a typed composer and redacted manifest without changing provider behavior in one step. Compatibility proceeds in this order:

1. Observe: produce the manifest beside the current composition and compare hashes/byte counts in tests; do not expose bodies or secrets.
2. Separate: render runtime, agent, workspace, project, task, capabilities, and continuation independently. Preserve current provider transports behind adapters.
3. Isolate: move agent identity out of shared repository files; use task-private overlays or native system channels. Repository memory remains byte-for-byte user-owned.
4. Deduplicate: remove inline/file double delivery after provider launch-path probes, and replace repeated task/project prose with typed pointers where supported.
5. Enforce: reject cross-agent session/home reuse and stale skill/MCP material; clean managed capability state on reuse.
6. Retire compatibility shims only after the same-agent resume, existing project memory, and every supported provider fixture pass.

Contract tests must cover: two agents on one project; different providers for one agent; same-agent session resume; failed resume to a cold turn; repository memory preservation; skill slug collision; managed-empty MCP clearing; size ceilings per layer; deterministic ordering/deduplication; and redacted diagnostics. The initial regression test in `context_composition_contract_test.go` pins the most important boundary now: common workspace/project facts are shared, while identity and bound skill names remain agent-specific.
