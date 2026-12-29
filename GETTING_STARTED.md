<!-- Images use a CDN pinned to a commit because raw.githubusercontent.com sometimes returns 503. When an image changes, push it first and then update the commit in these URLs. -->
# Getting Started · Multica - Tree Diagram ver.

[← README](README.md) · [中文简介](README.zh.md) · [Release notes](RELEASE.md)

Bring up the flavored fork on your own machine, then build a small Super Agent workflow with a research goal, delegated work, shared evidence and supervised computation.

> Use this edition's source files throughout. The upstream installers and image tags documented in other guides target upstream Multica.

## 1. Prepare and start the workspace

**Requirements**

- Docker with Compose v2, Make, OpenSSL, and available ports **3000** (web) and **8080** (API). The first source build downloads dependencies and can take several minutes.
- Go **1.26.6 or newer** for building a native CLI from this release. See `server/go.mod` for the toolchain requirement of the checked-out revision.
- At least one installed and authenticated agent CLI on the machine that will execute work. For example, Claude Code (`claude`) or Codex (`codex`). Each provider has its own login and usage limits.
- Python 3 is needed only for the optional compute example below.

If you received a source archive, verify its `SHA256SUMS` before extraction. Use `shasum -a 256 -c SHA256SUMS` on macOS. Keep only the intended archive in that download directory. The release contains source, lockfiles and build definitions.

```sh
sha256sum -c SHA256SUMS
tar -xzf multica-tree-diagram-2026.12-rc2-*.tar.gz
```

Run the following inside the extracted source folder (or your checkout). On a clean setup, the Make target creates `.env` and generates credentials.

```sh
umask 077
make selfhost-build
curl --fail http://localhost:8080/health
```

The stack contains the Web UI, Go API, and PostgreSQL 17 with pgvector. Local services bind to loopback by default. Open [http://localhost:3000](http://localhost:3000) to sign in.

For normal sign-in, configure your email provider through `.env` for normal use. In an isolated local trial without email delivery, request a verification code in the browser and retrieve the code from the backend logs.

```sh
docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml logs --tail=100 backend
```

Keep your `.env`, tokens and verification codes private. See [self-hosting configuration](SELF_HOSTING.md#step-2--log-in) for email delivery and production login settings, and [advanced configuration](SELF_HOSTING_ADVANCED.md) before exposing an instance through a TLS reverse proxy.

## 2. Connect an agent runtime

Build the CLI from the same source on the machine where you will use it.

```sh
make build
mkdir -p "$HOME/.local/bin"
install -m 755 server/bin/multica "$HOME/.local/bin/multica"
export PATH="$HOME/.local/bin:$PATH"
multica version
```

These are Linux/macOS commands. The Go build target produces `multica.exe` on Windows. Install the matching native binary on each participating runtime.

Use a named profile to keep this connection independent of any existing Multica installation. The setup command connects to the API, signs you in through the browser, and starts or reconnects the local daemon.

```sh
multica --profile workspace-edition setup self-host \
  --server-url http://localhost:8080 \
  --app-url http://localhost:3000

multica --profile workspace-edition daemon status
```

For a second machine, replace both URLs with the addresses it can reach. The agent daemon runs on that machine and detects its installed provider CLIs. Check **Runtimes** in the workspace to confirm the computer and the provider are registered. Choose a provider that is installed and signed in.

### Bind a project to its own working directory

Different projects often have different datasets, repositories and notes. Attach the appropriate local directory from **Project → Resources** in Desktop, where you can pick a directory on the connected runtime. In a terminal, you can link a directory on a specific registered daemon:

```sh
multica --profile workspace-edition project resource add PROJECT_ID \
  --type local_directory --daemon-id DAEMON_ID \
  --local-path /absolute/path/to/example-project
```

Use actual IDs and an existing absolute directory on that daemon. The binding is per project and per daemon. **Direct** mode performs work in that directory and serializes access. For a Git working directory, choose **Parallel** (CLI `--execution-mode worktree`) to run independently in isolated worktrees. See [local directory resources](apps/docs/content/docs/project-resources.mdx#add-a-local-directory).

## 3. Assign your first issue

1. Create a workspace, then a **Development** project called *Example Lab*.
2. In **Agents**, create an agent named *Research assistant*. Choose an available runtime and provider.
3. Open the project's **Issues** page and create an issue called *Make a tiny reproducible report*. Assign it to your new agent.
4. Ask it to create a Markdown report containing a small calculation and the command used to reproduce it.
5. Open its run history to inspect execution. When it returns the result for review, read the evidence and decide whether to accept or request changes.

The project Home shows live activity by project. When an agent finishes, its issue conversation remains available for future follow-ups. The bottom status bar emphasizes active work and alerts; click it for complete task and quota details.

### Establish Project Home as the shared context

Open the project's **Home** tab. Edit the Markdown brief to record the project's goal, definitions, reproducibility rules, what counts as evidence, and useful references. Add links and project resources for larger documents or data. The brief and resource information are available to project-bound agent runs. Inspect the current project digest on demand:

```sh
multica --profile workspace-edition project home PROJECT_ID
```

Keep the project brief focused on durable context. The Project Manager's revisioned memory records its evolving coordination decisions and next actions, while issue conversations retain individual work and evidence.

### Build your first tree-based Super Agent

1. Create a **Research** project and open **Tree**. Use a root question such as *Can the experiment reproduce the target error within 5%?*
2. Create the managers from the built-in roles, then assign the Project Manager from the project's properties or with the commands below. Give the manager an authorized goal and define how to accept results.
3. Split the root into branches for implementation, independent reproduction and error analysis. Assign agents to the work; choose different providers or runtimes when helpful.
4. Review the nodes' evidence and conclusions in **Consensus** and **Reports**. The tree tracks activity separately from scientific verdicts; the project time axis tracks task and compute activity.

```sh
multica --profile workspace-edition agent template list
multica --profile workspace-edition agent create --template research-manager --runtime-id RUNTIME_ID
multica --profile workspace-edition agent create --template node-manager --runtime-id RUNTIME_ID
multica --profile workspace-edition project manager set PROJECT_ID research-manager
multica --profile workspace-edition project update PROJECT_ID --default-node-manager node-manager
```

For a Development project, use `--template development-manager` and assign it with `project manager set`. Each role is a starting point copied into the new agent. Edit it on the agent's **Instructions** tab to add your team's agents, conventions and limits.

![Research tree example with demonstration node states](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/research-tree.png)

The manager, delegated agents and supervised compute together form the Super Agent. Agents can inspect the offline instructions for the available operations before changing the tree:

```sh
multica guide research PROJECT_ID
```

Use the actual project ID. From a standalone terminal connected to the workspace-edition profile, prefix network commands with `multica --profile workspace-edition`. During an agent run, Multica supplies the run's connection and task context so the agent uses plain `multica`.

### Send messages and subscribe across conversations

In the manager conversation, type `@` and choose a target under **Send to conversation**, such as another Issue or Research node. The original message stays in your conversation and a copy reaches the target conversation, where its owner can continue. To navigate without sending a message, choose the Issue or Project link instead.

Open an Issue's information panel and use **Subscribers** to add the relevant member or agent. In **Linked progress**, use **Link issue** (or **Link node** in a Research node) to follow another task's completion, blockers and milestones in the current issue. The current issue's subscribers and assignee receive these updates. This is useful when an implementation depends on an experiment or when a Project Manager needs to follow delegated work.

## 4. Dock the evidence

From the assigned agent's task, publish a locally created report into its conversation. Replace `ISSUE_ID` before executing:

```sh
multica issue pin publish report.md --issue ISSUE_ID
```

The response contains a `link` for the pinned file. Put it in the conversation as a Markdown link, for example `[Open report](LINK_FROM_JSON)` with the returned URL in place of the placeholder. Clicking it opens the appropriate conversation and selects the file in its sidebar. You can also use the sidebar's copy-link controls. Later, update the file and repeat the command to refresh its tab. Publish related files together when you have them:

```sh
multica project pin publish PROJECT_ID results.png report.pdf --issue ISSUE_ID
```

The project command checks that the selected Issue belongs to that project. Individual Chat sessions also support `multica chat pin publish report.md --chat SESSION_ID`. Each conversation maintains its own labels, even when several belong to the same project. Use `multica issue pin link --issue ISSUE_ID` for a link to the whole sidebar, or add `--label report.md` to select a file.

For a live file from a mounted project, explicitly pin its relative path into a conversation:

```sh
multica project pin add PROJECT_ID --issue ISSUE_ID --label Draft --path paper/draft.pdf
```

Uploaded attachments work even without a project directory. Self-contained HTML previews are supported up to 1 MiB. Inline assets into that HTML; separate tabs are independent previews.

![Native Markdown evidence beside the issue conversation with demonstration data](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/dock-light.png)

## 5. Run a compute pilot

Ask an agent executing an issue to run the following in its task directory. This small example needs only Python's standard library and writes a predictable result.

```sh
cat > experiment.py <<'PY'
import json
from pathlib import Path
from sys import argv

n = int(argv[1])
result = {"n": n, "sum_squares": sum(i * i for i in range(1, n + 1))}
Path("result.json").write_text(json.dumps(result) + "\n")
PY

multica compute submit --class test --workload sum-squares \
  --output result.json -- python3 experiment.py 1000
```

The daemon supervises the test on one CPU. Copy the job ID from the submission.

```sh
multica compute status JOB_ID
```

The result should contain `n = 1000` and `sum_squares = 333833500`. Open **Compute** in the workspace sidebar to see the dedicated host and job dashboard. It displays execution state, elapsed time, resource profile, and artifacts. Jobs that report progress show completion, rate, estimated time remaining (ETA), and trend. Production jobs show predicted wall time and memory alongside actual measurements once available.

Verify the result before scaling. Larger production jobs must cite a successful test of the same workload. For example, replace `JOB_ID` with the successful pilot's ID and request a tenfold problem size:

```sh
multica compute submit --class production --workload sum-squares \
  --from-test JOB_ID --cores 1 --size-factor 10 \
  --output result.json -- python3 experiment.py 10000
```

The daemon uses the pilot to estimate the job's footprint against current host resources. Use `multica guide compute` and `multica compute submit --help` for sizing, admission and remote placement. The workload itself determines how much CPU and parallelism it actually uses.

## 6. Optional integrations

| Capability | Setup |
| --- | --- |
| **Quota bridge** | Set `MULTICA_QUOTA_BRIDGE_URL` and, if needed, `MULTICA_QUOTA_BRIDGE_TOKEN` on the API. Restart the API. Return aggregate, shareable quota snapshots using the [bridge protocol](docs/quota-bridge.md). |
| **Project resources** | Attach repositories, files, and notes under project settings. Use `multica guide project PROJECT_ID` for CLI workflows. |
| **Remote compute** | Connect another runtime with a shared storage location, then choose a host using `multica compute submit --help`. Use a representative test on the target host before scaling. |
| **Agent workflows** | Run `multica guide` on the matching CLI for issue, project, research and compute operations. |

## Stop, troubleshoot and upgrade

Stop the named daemon profile and the Compose stack when you finish a local trial. The database volume is retained.

```sh
multica --profile workspace-edition daemon stop
docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml down
```

If the web UI cannot reach the API, check the published ports in `.env` and inspect state without changing anything:

```sh
docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml ps
multica --profile workspace-edition auth status
multica --profile workspace-edition daemon status
```

For upgrades, back up database and file storage, consult [release notes](RELEASE.md), then rebuild the server/Web and native CLI from the intended revision. Upgrade the daemon to the matching binary. Allow its current work to finish before restarting.

For further detail, see [CLI and daemon commands](CLI_AND_DAEMON.md) and [self-hosted configuration](SELF_HOSTING_ADVANCED.md).

## Attribution

Tree Diagram is an independent flavored fork of [Multica](https://github.com/multica-ai/multica). It retains the [Multica License](LICENSE), including additional conditions in Part I, and the upstream [NOTICE](NOTICE).
