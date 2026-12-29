# Multica - Tree Diagram ver. · 2026.12 RC2

This source candidate is a modified distribution built on [Multica](https://github.com/multica-ai/multica). It is an independent fork. Upstream installers, hosted services and prebuilt images referenced in the upstream documentation serve other versions. Build this copy from source.

## Upgrading from RC1

Before starting the API, migrate any account restrictions into private, comma-separated
`MULTICA_DISABLED_USER_IDS` and `MULTICA_DISABLED_USER_EMAILS` settings. Empty lists block
no accounts. Set `MULTICA_ESCALATION_CONTACT` to a workspace member if a dedicated
escalation recipient is required. Without one, escalation uses the verified task
originator and fails if no eligible recipient is available.

The status bar shows quota **used**. The [optional quota bridge](docs/quota-bridge.md)
shares aggregate readings with the dispatch view and CLI scheduling. The CLI now
uses the server snapshot for `--after-quota`. Use `--at` when readings are unavailable.
Keep credentials in the API environment. Only publish aggregates safe to share
across all workspaces on that server.

## Changes

- Home groups activity by project, puts active work first and shows Compute jobs alongside running agent tasks when space allows. Live updates and a foreground refresh keep the timeline current. Sorting respects reduced motion.
- Built-in roles for a research manager, development manager and node manager. Run `multica agent template list`, then `multica agent create --template NAME --runtime-id RUNTIME_ID`. Existing agents are not changed.
- Compute appears directly after Chat. The embedded ChatGPT viewer, floating launcher and gateway proxy have been removed. Replace any separately installed gateway configuration as well. The included gateway returns HTTP 410 on old viewer URLs.
- Pin ownership is per conversation (Issue, its Research node or Main Agent, or an individual Chat). Project Files remains the source for browsing mounted files, while `pin add` explicitly pins a relative path in a selected conversation. Agents can also publish multiple local files without a project directory. The result includes a link to the selected tab, and the sidebar has copy-link controls. Run the command again after editing to replace the same tabs in that conversation.
- The shared pin dock animates opening and closing, preserves the conversation's reading position on wide displays and uses the application's Markdown styles and theme. The README and Getting Started guide introduce the tree-based Super Agent and show actual application screenshots captured with illustrative data.

```sh
multica project pin publish PROJECT_ID index.html plot.png draft.pdf --issue ISSUE_ID
```

Each file becomes an attachment to the selected conversation, subject to its access permissions. Filenames must be distinct within the batch. For a single file, use `--label Draft` to keep the tab stable across filename changes. Earlier uploads remain as attachments. Use meaningful revisions to limit storage. Mounted files refresh from metadata every ten seconds while open. The dock renders self-contained HTML up to 1 MiB with inline scripts on Web and a static fallback in Desktop. Inline assets into the HTML before publishing. Separate tabs do not serve as a website directory. Remote development servers are outside this release.

During the upgrade, existing project-wide attachment pins with verified Issue ownership migrate into their respective Issues. Older project path pins have no reliable conversation identity; use `multica project pin legacy-list PROJECT_ID` to recover their labels and paths and `multica project pin add ... --issue ISSUE_ID` to repin the ones you need. Upgrade the CLI and daemon to use the new endpoints. Provide an explicit `--issue` or `--chat` in sessions started before the daemon upgrade.

## Build for a local trial

Use Docker with Compose v2 and a free pair of local ports (3000 and 8080). Run these commands from a fresh extraction. Use a fresh project name and keep the generated secret private.

```sh
umask 077
test ! -e .env && printf 'JWT_SECRET=%s\n' "$(openssl rand -hex 32)" > .env
docker compose -p multica-trial -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build
curl --fail http://localhost:8080/health
```

Open http://localhost:3000 after the services start. Check that Compute opens from the sidebar, Chat has one floating launcher and project activity updates. For an upgrade, back up the database and file storage first. See [self-hosting](SELF_HOSTING.md) for configuration. Stop the trial without removing its volumes with the following command.

```sh
docker compose -p multica-trial -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml down
```

## Source and terms

The archive includes the application sources, dependency locks, migrations and build definitions. It omits local agent state, environment overrides, private research fixtures and related tests, operator notes and upstream publication automation. The release checksum covers the compressed file. Run `sha256sum -c SHA256SUMS` beside the archive before extraction.

The complete [Multica License](LICENSE) and [attribution notice](NOTICE) apply. This is a source-available distribution. Read Part I for conditions on third-party hosting, commercial embedding, branding and attribution. Keep both files with redistributed copies.

## Agent workflow

Upgrade the CLI and daemon together. Run `multica guide` for the offline index
of project, research, issue and compute instructions. Existing user and
workspace policies still apply. An agent answering later comments in the
same issue can target each one with its own `--parent`. The server still
checks the issue and requires an explicit target for comment-triggered runs.
