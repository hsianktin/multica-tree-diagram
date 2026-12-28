<!-- Images use a CDN pinned to a commit because raw.githubusercontent.com sometimes returns 503. When an image changes, push it first and then update the commit in these URLs. -->
<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/logo-dark.svg">
  <img src="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/logo-light.svg" width="64" alt="Multica logo">
</picture>

# Multica - Tree Diagram ver.

### The workspace for the Super Agent era

**Coordinate agents and computation in one project. Carry an ambitious goal through execution, evidence, and review.**

Tree Diagram is an independent flavored fork of [Multica](https://github.com/multica-ai/multica) for long-running engineering, research and operational work, with long-lived project context, hierarchical agent collaboration, supervised computation, and human review.

[**Get started**](GETTING_STARTED.md) &nbsp;·&nbsp; [Explore the workspace](#explore-the-workspace) &nbsp;·&nbsp; [Release notes](RELEASE.md) &nbsp;·&nbsp; [中文](README.zh.md)

<sub>Self-hosted · Bring your own agents and compute · Source-available</sub>

</div>

![The Multica Super Agent: persistent Project Home, two coordination structures, supervised compute and evidence review](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/super-agent-system.svg)

## Our core idea: the project is the persistent unit of collaboration

Agent work becomes more useful as it accumulates context, evidence and decisions over time. We treat the **project** as the durable unit of coordination, and each agent run as an execution step within it. The goal, collaboration structure and progress remain inspectable as agents yield, resume, or hand work to another agent.

Super Agents need four things:

- **Persistent context.** Every project carries a shared goal, methodology, resources and acceptance criteria.
- **Explicit coordination.** A manager delegates work with traceable requests and reviews; tree-based coordination makes dependencies and handoffs visible.
- **Unified Agent + Compute coordination.** Agent turns and supervised computations are both first-class work. Their queues, resource states, progress and completion events are visible together. An agent can yield during a long calculation and resume from its result.
- **Reviewable results.** Outputs, decisions and their provenance stay with the work, so humans and agents can inspect them before advancing.

Imagine a complex project that takes days to complete. One agent plans the work, another implements a solution, and a third reviews the results. Compute jobs run on your machines while the manager coordinates the next steps. You can open the relevant conversation, inspect an artifact, or intervene in a decision at any point.

Tree Diagram extends the issue and agent foundations of upstream Multica to support this **tree-based Super Agent** workflow. The Project Manager owns the coordination conversation. Each branch can preserve its own question, context, dependencies, execution history and conclusions. The whole project retains its state between agent runs, so work can continue as results arrive.

| Development | Research |
| --- | --- |
| **Manager-led execution.** Organize work into dependent issues, delegate implementation and review, and track handoffs through project coordination. | **Tree-based inquiry.** Decompose an open-ended problem into branches, track dependencies and review each branch’s results. |

Both modes use real agents on connected runtimes, with shared project context, persistent conversations and reviewable outcomes. Choose the mode that matches the work.

### Visualize how agents collaborate

Every project has a dedicated **Coordination** tab with two complementary views. The topology shows who is interacting with whom and where a handoff is stuck. The timeline shows when requests, decisions and work happened.

#### Development · Manager-centric topology

![Development coordination view showing a project manager connected to issue conversations](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/development-coordination.png)

Follow delegated work and review requests across the issue network.

#### Research · Tree-centric topology

![Research coordination view overlaying interaction paths onto the project research tree](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/research-coordination.png)

Follow conversations along the research hierarchy, with interaction paths overlaid directly on its nodes.

Select an interaction to inspect the original record and its state. Filter for open exchanges when you want to find blocked or unanswered requests, or show all exchanges to understand the project’s coordination history. Both screenshots show the running application with a matched synthetic fixture of six conversations and five exchanges.

## Why Tree Diagram?

Agent collaboration tools already solve important parts of orchestration. Tree Diagram applies these ideas at the level of a persistent project, bringing coordination, computation and evidence into the same workspace.

| Approach | Primary focus | Tree Diagram extends the workflow with |
| --- | --- | --- |
| [Claude Code agent teams](https://code.claude.com/docs/en/workflows) | A lead agent coordinates peer sessions through shared tasks. | Cross-provider agents and runtimes, persistent project structure, interactive coordination history, and compute jobs on connected machines. |
| [CrewAI](https://docs.crewai.com/v1.14.6/en/concepts/crews) | Role-based agent teams and configurable execution strategies. | An operational workspace for existing agent CLIs, task assignment, resource monitoring, artifact review and handoffs. |
| [LangGraph](https://docs.langchain.com/oss/python/langgraph/overview) | Programmable orchestration graphs, persistent state and human intervention. | Ready-to-use project-level issue and research topologies, live Agent and Compute coordination, plus conversations that expose evidence and decisions. |
| Upstream [Multica](https://multica.ai/docs/how-multica-works) · [Projects](https://multica.ai/docs/projects) | Agent identities, issue execution, workflows, connected runtimes and local project resources. | Dedicated Project Manager memory, Research Tree, two interactive coordination topologies, supervised Compute with resource admission and ETA, durable resource-event waits, conversation-owned live previews and a unified progress timeline. |

### The concrete advantages we build into this fork

| Capability | Implementation and practical benefit |
| --- | --- |
| **Closed-loop delegation and recovery** | Decision packets bring a parent or manager the objective, acceptance criteria, evidence and unresolved gaps. Decisions such as request changes, reassign and escalate are recorded, with a verified successor task for agent handoffs. The manager can therefore advance work after review, recover from a missing handoff or route a blocker to its owner. |
| **Resource-aware Agent + Compute orchestration** | Active Front and AND critical-path signals influence Research dispatch order alongside priority and aging. Supervised jobs support profiled pilots, production admission, host environment fingerprints, remote placement and durable terminal callbacks. Resource-event subscriptions resume waiting conversations when conditions are met. |
| **Coordination observability for the whole project** | Two interactive topologies and a timeline expose actual inter-conversation exchanges and execution records. The UI distinguishes recorded states, inferred missing replies and incomplete history. Project Home and the workspace status bar bring Agent work, Compute activity and resource waits together. |
| **Persistent context and review in the same conversation** | Project Manager memory is revisioned and project-scoped. Tasks receive relevant project context and can discover optional CLI workflows on demand. Conversation-specific pins, multiple file publication, cross-conversation links and saved evidence allow humans and agents to inspect results and resume work in place. |

These are capabilities available in this edition today. Research mode additionally offers structured propositions, a Consensus pool and versioned reports for teams that need them.

See the [research and project guide](server/internal/service/builtin_skills/multica-projects-and-resources/SKILL.md) and [decision notice guide](server/internal/service/builtin_skills/multica-working-on-issues/SKILL.md#decision-notices-answer-with-one-recorded-decision) for the operational details.

### An example of unified scheduling

A manager delegates analysis to an agent. The agent runs a one-core pilot, uses its profile to submit a larger Compute job and yields its conversation. The Compute scheduler controls CPU and memory admission on the selected host. Completion returns to the originating agent, while the manager can see both the waiting conversation and the running calculation in the workspace.

If quota, runtime connectivity or compute capacity becomes unavailable, durable event subscriptions let conversations resume when the condition is satisfied. Agent dispatch and Compute admission use their respective resource rules under the shared project context. This gives researchers and engineers an inspectable execution loop across interactive Agent work and long-running computation.

## Explore the workspace

### See your entire project portfolio at a glance

![Workspace Home with running agents, Compute jobs and timelines grouped by project](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/home.png)

Workspace Home brings active agent runs, Compute jobs, issue milestones and research-node activity together on an automatically refreshed timeline. Project ordering emphasizes active work. Quiet projects and outstanding decisions remain discoverable, and an attention-focused status bar shows important execution and resource states.

### Coordinate a team around a persistent goal

| **Research Tree and Main Agent** | **Project Home and shared context** |
| :--- | :--- |
| [![Research Tree next to the Project Manager conversation](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/research-tree.png)](docs/assets/workspace-edition/research-tree.png) | [![Project Home showing objectives and project resources](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/project-context.png)](docs/assets/workspace-edition/project-context.png) |
| Organize dependencies, evidence and verdicts around a research question. | Maintain a shared brief, methodology, constraints, resources and links for project-bound tasks. |

- **Project Manager.** A dedicated Main Agent conversation and revisioned memory preserve coordination decisions, delegated work, review requests and next actions.
- **Coordination records.** Inspect recorded requests, decisions and run receipts in the Coordination tab, or query the same evidence with `multica project coordination PROJECT_ID`.
- **Connected conversations.** Issues, Main Agent and research nodes have persistent threads. Address another conversation through the @ picker, subscribe members or agents to an Issue, and link task milestones across conversations.
- **Project-bound directories.** Connect distinct repositories, datasets and notes to each project on a selected runtime. Direct execution serializes access to a directory. Parallel execution uses isolated Git worktrees where supported.

### Give agents access to real computation

![Dedicated Compute dashboard with a running simulation, host resources, progress and predicted duration](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/compute-estimates.png)

Agents can submit long-running computations to supervised local or remote hosts rather than keep an interactive turn alive until a program exits.

| Capability | What you can inspect |
| --- | --- |
| **Pilot and scale** | Run a representative test, estimate CPU, memory and wall time, then submit production work through resource admission. |
| **Track execution** | View queue state, live host load, progress, execution rate and ETA when measurements are available. |
| **Review results** | Retain commands, revision and parameters, logs, checksummed artifacts and actual resource use. Terminal callbacks return to the originating task. |
| **Yield and resume** | Subscribe to Compute completion or capacity, usable provider quota, or runtime connectivity. Resource notifications are advisory; the scheduler controls actual admission. |

An optional [Quota Bridge](docs/quota-bridge.md) provides shareable provider allowance readings for the workspace status bar and scheduling. Provider credentials remain on your runtimes. The CLI exposes on-demand guidance with `multica guide`, allowing agents to discover the relevant workflows as they need them.

### Keep evidence beside the conversation

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/dock-dark.png">
  <img src="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/dock-light.png" width="100%" alt="Issue conversation beside a pinned Markdown report with trial results and reproducible commands">
</picture>

An Agent can pin a Markdown report, PDF, figure or self-contained HTML preview beside the conversation. Each Issue, research node, Main Agent conversation and independent Chat owns its own pins.

Publish several files in one operation, update a named file as work evolves, and share a link that opens the appropriate conversation and preview. Uploaded snapshots work without a local project mount.

<sub>Application screenshots above use demonstration workspaces and synthetic data. The first diagram illustrates the coordination model and its feedback loop.</sub>

## From a goal to a reviewed result

Try a small project demonstrating how the pieces work together.

1. **Define.** Create a Development or Research project, give its manager a goal and record the acceptance criteria on Project Home.
2. **Delegate.** Create issues or research branches for implementation, independent testing and analysis. Assign them to available agents and connect the relevant project directories.
3. **Execute.** Run a Compute pilot, inspect its profile, then submit a larger job when the result and resource estimate support scaling.
4. **Share.** Publish figures and a reproducible report into the conversation. The manager reviews the evidence and requests further work or records a conclusion.
5. **Continue.** Keep the conversation, reports, artifacts and coordination history accessible for another round of work.

From inside an assigned agent task, for example:

```sh
multica compute submit --class test --workload experiment \
  --output result.json -- python3 experiment.py 1000

multica issue pin publish results.png report.pdf --issue ISSUE_ID
```

Use the job status to inspect the output before scaling. The complete [compute pilot walkthrough](GETTING_STARTED.md#5-run-a-compute-pilot) includes a reproducible Python example, and the [Super Agent walkthrough](GETTING_STARTED.md#build-your-first-tree-based-super-agent) shows how to set up the research hierarchy.

## Quick start

Build this edition from its source checkout or release archive. On Linux or macOS you need Docker with Compose v2, Make and OpenSSL, and Go to build the matching CLI.

**1. Start the workspace**

```sh
umask 077
make selfhost-build
```

Open **[localhost:3000](http://localhost:3000)**. The API listens on port 8080 by default.

**2. Connect your first agent runtime**

Install and authenticate a supported coding agent CLI (e.g. Claude Code or Codex), then build and install the matching Multica CLI:

```sh
make build
mkdir -p "$HOME/.local/bin"
install -m 755 server/bin/multica "$HOME/.local/bin/multica"
export PATH="$HOME/.local/bin:$PATH"

multica --profile workspace-edition setup self-host \
  --server-url http://localhost:8080 \
  --app-url http://localhost:3000
```

**3. Give your agent a real task**

Create a workspace and a Development or Research project, register an Agent on the connected runtime, then assign an Issue or research branch. Follow the result in its conversation and the workspace timeline.

The [Getting Started guide](GETTING_STARTED.md) walks through setup, login, a first issue, project contexts, the research tree, pinned evidence and a measured Compute job. Use this edition's source and CLI. The official upstream installers and images target upstream Multica.

## Documentation

| | |
| --- | --- |
| [Getting Started](GETTING_STARTED.md) | Install, connect a runtime and run your first workflow |
| [Release notes](RELEASE.md) | Edition features, compatibility and upgrade notes |
| [CLI & daemon guide](CLI_AND_DAEMON.md) · [Event subscriptions](CLI_AND_DAEMON.md#event-subscriptions-for-agents) | Commands, task execution and durable waits |
| [Quota Bridge](docs/quota-bridge.md) | Optional quota integration protocol |
| [Self-hosting](SELF_HOSTING.md) · [Advanced configuration](SELF_HOSTING_ADVANCED.md) | Deployment and host configuration |
| [Architecture and conventions](CLAUDE.md) · [Contributing](CONTRIBUTING.md) | Development workflow and shared packages |
| [Upstream Multica documentation](https://multica.ai/docs) | Foundation features, agents and community |

## Architecture

The shared Go/React monorepo provides the Web and Electron interfaces, API, persistent data, and coordination logic. The CLI and a local daemon drive installed agent CLIs and supervise computation on connected machines.

```mermaid
flowchart LR
  UI["Web / Desktop"] <--> API["Go API + WebSocket"]
  API <--> DB[("PostgreSQL")]
  CLI["Multica CLI"] <--> API
  API <--> D["Runtime daemon"]
  D --> A["Installed agent CLIs"]
  D --> C["Supervised Compute"]
  API -. optional .-> Q["Quota bridge"]
```

The [Getting Started guide](GETTING_STARTED.md) covers the source-built Web self-hosting path. Desktop and mobile sources are included, with their own build and release requirements.

## Upstream and license

Tree Diagram is an independent, source-available flavored fork of [Multica by Multica, Inc.](https://github.com/multica-ai/multica), built on the work of its upstream contributors. The original product name, logo, copyright and attribution apply.

The complete [Multica License](LICENSE) and [NOTICE](NOTICE) govern this distribution, including Part I's additional conditions for third-party hosting, commercial embedding and branding. Keep both files when distributing source. See [upstream releases](https://github.com/multica-ai/multica/releases) for the original project's release history.
