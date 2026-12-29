---
name: multica-runtimes-and-repos
description: "Use when a Multica runtime or daemon misbehaves: agent not running, task not claimed, runtime offline, workdir or session reuse, repository checkout."
user-invocable: false
allowed-tools: Bash(multica *)
---

# Multica Runtimes and Repos

## Quick start

For "agent did not run" or "repo checkout failed", read the chain before changing anything:

```bash
multica agent get <agent-id> --output json
multica runtime list --output json
multica repo checkout <repo-url>
```

Runtime and repo commands affect active agent execution. Do not restart daemons, update runtimes, or check out arbitrary repos just to test.

## Core model

A runtime is the execution target behind an agent. A daemon owns local runtime processes and claims queued tasks from the server.

The chain is:

1. user action creates or updates an `agent_task_queue` row;
2. the task points at an agent and runtime;
3. server wakes the runtime over daemon websocket when possible;
4. daemon polls/claims the task;
5. server returns task context, repos, project resources, prior session/workdir hints, and task token;
6. daemon prepares a workdir and launches the provider CLI;
7. `multica repo checkout` talks to the local daemon, not directly to GitHub.

A daemon started with `--compute-only` (or `MULTICA_DAEMON_COMPUTE_ONLY=true`) is a pure compute host: it registers no runtimes, so no agent can run on it and no task is ever claimed there. It only reports its host to the Compute page and runs compute jobs. A machine that shows on the Compute page but has no runtimes is expected in that mode, not a broken daemon.

For a large local run, check the shared mount and free space first. Stage replay inputs under `/mnt/storage/.tmp/$MULTICA_TASK_ID/<run>` or use the owning issue UUID in place of the task ID. Use the configured shared root when it differs. Pass that directory to both `--workdir` and `--artifact-root`. The simulator writes relative traces in its working directory regardless of TMPDIR. Archive full clocks and verify evidence in the project before releasing scratch. Small jobs can still use the task workdir.

Agents reach a compute-only host with `multica compute submit --host <name>|auto`. The server routes the job to that daemon in its next compute report; the workdir and artifact root must be under the shared root (`/mnt/storage`), and the daemon stages the workdir into local scratch, runs it there and copies changed files back. A placed job that shows `queued` with "awaiting pickup" for more than a report interval means the target daemon is offline or runs a binary without placement support (its Compute host lacks `accepts_placement`).

On Linux, each compute job uses a child subreaper to collect detached workers on exit. Low space on a work or artifact volume can end the job with `disk_limit` before or during execution. The threshold is the smaller of 5 GiB and 5% of the volume. Check the callback and preserve partial traces before a new attempt.

An issue-owned job keeps its original submitter, task and manifest when the issue is reassigned. Ordinary terminal callbacks follow the current authorized issue assignee at dispatch. The current assignee can inspect the local manifest and request cancellation through the local or remote control path; use the same job ID and preserve the original evidence. The Compute list distinguishes the submitting agent from the issue assignee.

Test runs have no wall-time deadline unless `--max-wall <duration>` is supplied, whether run locally or placed. The daemon averages progress over longer intervals when advances are reported infrequently, and omits ETA while a job is stalled. A slowing or stalled trend is shown in `multica compute status` and on the Compute page but posts no issue notice and never stops a job; use `multica compute cancel <job-id>` to stop one manually.

## CLI

```bash
multica runtime list --output json
multica runtime usage <runtime-id> --output json
multica runtime activity <runtime-id> --output json
multica runtime update <runtime-id> --target-version <version> --output json
multica runtime delete <runtime-id>
multica repo checkout <url>
multica repo checkout <url> --ref <branch-or-sha>
```

`runtime update` and `runtime delete` are writes. Starting a runtime update is limited to its owner or a workspace owner/admin; the original initiator may keep polling that specific in-flight request if their admin role changes. `runtime delete` removes a runtime registration; if active agents are still bound, it refuses unless the user explicitly passes `--cascade`, which unbinds those agents and cancels their queued/running tasks before deleting the runtime. Unbinding keeps the agents and everything they own — instructions, skills, chats, labels, channel installations, autopilots and task history — and only clears `agent.runtime_id`; an unbound agent cannot run until it is bound to a runtime again (`multica agent update <id> --runtime-id <runtime-id>`), and every trigger path refuses it with `agent_runtime_required`. `repo checkout` creates a dedicated branch in the task working directory. Most runtimes use a linked worktree; Linux and Windows Codex use task-local Git metadata so a task can stage and commit without making the shared `.repos` cache writable.

`repo checkout` requires both `MULTICA_DAEMON_PORT` and the injected task-scoped `MULTICA_TOKEN`; it is intended to run inside the active daemon task and from that task's workdir (or a descendant). The local daemon authenticates the token against its active-task registry, derives workspace/task/agent identity itself, and rejects a caller-supplied workdir outside that task. If either variable is absent, you are not in the normal agent checkout path. When a project `github_repo` resource has `resource_ref.ref`, `repo checkout <url>` uses that ref by default for the current task; an explicit `repo checkout <url> --ref <branch-or-sha>` overrides it.

## Task CLI boundary

The daemon injects a task-scoped `mat_` credential for Multica API commands and a private task-local Multica configuration root. Inside that managed task context:

- API commands such as `issue list`, `issue get`, and `issue runs` use the injected task identity and never fall back to the daemon Owner's saved Multica profile.
- `config show` and `config set` operate only on task-local Multica state. A missing task config root fails closed.
- `auth status` may verify the task identity but omits all token material from its output.
- `daemon status` and `daemon disk-usage` report on the runtime hosting this task: `status` probes the daemon-injected health port, and `disk-usage` scans the daemon-injected workspaces root. Both refuse `--profile`, `disk-usage` also refuses `--all-profiles` and `--workspaces-root`, and its STATUS column stays blank because filling it would spend the Owner's credential.
- Human/local profile and daemon commands — including `login`, `logout`, `setup`, `workspace switch`, local runtime profile path mutation, `daemon start` / `stop` / `restart`, `daemon logs`, and `daemon probe-runtimes` — are unavailable. `daemon stop` in particular would terminate the daemon running this task and every sibling task on it.

`MULTICA_DAEMON_PORT` alone is a weak, defense-in-depth signal for task-safe API and profile resolution, not task identity for human/local command rejection. Genuine tasks also carry `MULTICA_AGENT_ID` / `MULTICA_TASK_ID`, `MULTICA_TASK_CONFIG_ROOT`, or a daemon-managed workdir marker. When the port is the only signal, `daemon status` uses the selected host profile's derived health port; ordinary API and profile-resolving commands still fail closed. Host operators should not export `MULTICA_DAEMON_PORT`; the daemon derives its host health port from the selected profile and injects the variable into tasks itself.

The daemon still preserves the real `HOME` and XDG variables for provider tools such as `gh`, `aws`, `kubectl`, and npm. This is CLI resolution hardening, not hard filesystem confidentiality: a process under the same OS user can still open an explicitly known Owner path. Dedicated Unix users, containers, VMs, or an equivalent OS boundary are required for that stronger isolation.

## Debugging an agent that did not run

Check in this order:

1. Was a task supposed to be created? Inspect issue/comment/autopilot context.
2. Is the assignee an agent or squad? A squad routes to its leader.
3. Is the agent archived or bound to a runtime the actor cannot use?
4. Is the runtime online? `multica runtime list --output json`.
5. Did the daemon heartbeat recently? Runtime `last_seen_at` is the visible clue.
6. Did the task get claimed or is it stuck pending/running/waiting for local directory?
7. If repo checkout failed, classify it after checking whether repo context was
   present in the task/project context.

## Repos

The runtime brief lists repos available to this task. Treat that list as the authority for agent checkout unless the user explicitly asks to bind a new project resource.

Workspace repos and project resources are not the same thing:

- workspace repo metadata can appear in workspace context;
- `github_repo` project resources are durable project context and can affect future tasks; optional `resource_ref.ref` pins the default checkout ref for tasks in that project;
- `local_directory` resources point at a path owned by a daemon and carry local-machine assumptions.

Do not add a project resource just because `repo checkout` failed. First determine whether the user asked for durable project context or just a task checkout.

More source-backed details: `references/runtimes-and-repos-source-map.md`.

## Provider limit recovery

Issue/chat tasks automatically resume the same session and workdir after a provider
rate limit: the first retry is immediate, then exponential backoff (10s, 20s, 40s
with the default five-attempt budget). Codex and Claude Code errors are supported,
including terminal-mode quota failures. Usage limits wait for reported RFC3339 or
Unix reset timestamps, relative intervals, or Claude clock times with an explicit
IANA timezone, plus a one-minute margin, or increasing cooldowns
(1h, 2h, 4h, 8h) when no timestamp is available. A later reset always pushes
the retry further out. Billing/balance failures do not automatically retry.
Explicitly disabled retries (`max_attempts <= 1`) stay disabled; autopilot tasks
retain their own retry policy. This path does not query quota.

## Schedule an issue on an agent

```bash
multica issue schedule <issue-id> --agent <name-or-id> --at '2026-11-01T09:00:00-08:00'
multica issue schedule <issue-id> --agent <name-or-id> --after-quota codex
multica issue schedule <issue-id> --agent <name-or-id> --after-quota claude
```

This creates a single deferred run, without changing the issue's assignee or
starting the agent immediately. `--at` requires a future RFC3339 timestamp with
a timezone. The durable database queue promotes it when due and the runtime is
online; a busy runtime or another queued run can delay its start. The task reads
the issue's current content at execution time.

`--after-quota` reads the server's quota snapshot, selects the
earliest available account for the chosen provider, and waits for all exhausted
windows, including weekly caps and reported gateway cooldowns, plus one minute.
Use it where the snapshot describes the target agent's subscription; account selection
and provider/model configuration are not changed. Unknown quota data is an error;
use `--at` instead. This is a one-time quota snapshot; a new limit encountered at
execution is handled by automatic retry.

Inspect scheduled runs with `multica issue runs <issue-id> --output json`; cancel
one with `multica issue cancel-task <task-id>`. Private-agent invoke permissions
apply when scheduling.

## Delayed inputs from the web UI

Select a real agent from the mention picker in a comment, reply, or issue
description, then put a schedule immediately after that mention:

```text
@Agent #+5h Review this after the usage window recovers.
@Agent #2026-11-01T09:00:00-08:00 Run at this exact time.
```

The stored mention is the normal `mention://agent/<id>` link; a plain-text name
does not dispatch. Relative delays accept seconds/minutes/hours or days (up to
one year); absolute timestamps require their timezone. Each mentioned agent can
have its own schedule. Invalid, conflicting, zero, negative, or past schedules
are rejected; quoted/code examples do not dispatch. `/note` remains a note.

The comment is visible immediately; its input is stored as a separate deferred
task and is not merged into a busy agent's current input. The composer preview
shows the resolved local date/time and timezone. Pending inputs appear in the
issue execution log with a scheduled time and cancel action. Editing/deleting a
pending comment replaces/cancels its schedule. Issue-description text autosaves
keep the existing time; changing/removing a directive replaces/cancels it. A
scheduled description overrides the issue's automatic assignee-start behavior.

Existing invoke permissions, runtime-health and queue-slot checks still apply.
Actual execution can be later if the runtime is offline or busy.

## Inspect cache reuse predictions

`multica cache status` reads workspace model posteriors and accessible conversation predictions. Use `--issue <UUID-or-identifier>` or `--session <session-key-or-chat-UUID>` to narrow the conversation list. The estimated event is a subsequent request reading at least half its input from cache. A forecast contains the posterior mean, 90% credible interval and probability that the underlying reuse chance exceeds one half. The interval and confidence derive from the posterior grid. Running sessions, known next fresh sessions, compaction after the last measured request, missing session pointers, and unknown request boundaries have no forecast. A completed first task or a completed task that compacted or changed models still has a forecast when its last measured request is trustworthy. A route with zero observations is marked prior-only. This command does not start an agent or warm its cache.
