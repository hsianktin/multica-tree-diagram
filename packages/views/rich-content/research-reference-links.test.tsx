/**
 * Plain-text research references render as links to the exact
 * record in the owning project (DEMO1-2821).
 *
 * The real preprocess → RichLink → resolver → AppLink path runs; only the API
 * and workspace hooks are stubbed. Detection rules live in
 * editor/utils/research-references.test.ts; this suite covers resolution,
 * the plain-text fallbacks, and where a click navigates.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { NavigationProvider } from "../navigation/context";
import type { NavigationAdapter } from "../navigation/types";
import { ResearchProjectRenderContextProvider } from "../projects/research-project-render-context";

const PROJECT = "8f14e45f-ceea-4d0e-a1a2-9b1c0d3e4f5a";
const OTHER_PROJECT = "11111111-2222-4333-8444-555555555555";
const ENTRY = "4c59f621-4e8a-45b7-a4a2-dc1a958018d5";
const TWIN_A = "abcdef01-0000-4000-8000-000000000001";
const TWIN_B = "abcdef01-0000-4000-8000-000000000002";

const entity = (id: string, project = PROJECT) => ({
  id,
  workspace_id: "ws-1",
  project_id: project,
  created_at: "2026-12-01T00:00:00Z",
  entity_type: "LEMMA",
  title: `Entry ${id.slice(0, 4)}`,
  summary: "",
  status: "active",
  source_node_id: null,
  cited_node_ids: [],
  updated_at: "2026-12-01T00:00:00Z",
});
const report = (kind: "status" | "final", version: number) => ({
  kind,
  version,
  created_at: "2026-12-01T00:00:00Z",
  trigger_kind: "manual",
  root_status: "running",
  title: `${kind} ${version}`,
});

const api = vi.hoisted(() => ({
  getProjectTree: vi.fn(),
  getProjectConsensus: vi.fn(),
  projectReports: vi.fn(),
  getAttachmentTextContent: vi.fn(),
  listTasksByIssue: vi.fn(),
  listTaskMessages: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api,
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/acme/issues/${id}`,
    projectDetail: (id: string) => `/acme/projects/${id}`,
  }),
  useWorkspaceSlug: () => "acme",
}));

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  const issues = (await import("../locales/en/issues.json")).default;
  return {
    useT: (namespace: string) => ({
      t: (select: (bundle: typeof editor | typeof issues) => string) => select(namespace === "issues" ? issues : editor),
    }),
    useTimeAgo: () => "just now",
  };
});

vi.mock("../common/task-transcript/agent-transcript-dialog", () => ({
  AgentTranscriptDialog: ({ task, headerSlot }: { task: { id: string }; headerSlot: React.ReactNode }) => (
    <div role="dialog" aria-label={task.id}>{headerSlot}</div>
  ),
}));

vi.mock("../editor/link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

import { RichContent } from "./rich-content";

let push: ReturnType<typeof vi.fn<(path: string) => void>>;

beforeEach(() => {
  push = vi.fn<(path: string) => void>();
  api.getProjectTree.mockReset().mockResolvedValue({
    nodes: [
      { ...entity(TWIN_A), issue_id: ENTRY },
      { ...entity(TWIN_B), issue_id: null },
    ],
  });
  api.getProjectConsensus.mockReset().mockResolvedValue({
    entities: [entity(ENTRY), entity(TWIN_A), entity(TWIN_B)],
    edges: [],
  });
  api.projectReports.mockReset().mockResolvedValue({
    reports: [report("status", 4), report("final", 3), report("status", 3)],
    schedule: { hours: 0, next_at: null },
    root_status: "running",
  });
});

function renderContent(content: string, projectId: string | null = PROJECT) {
  const adapter: NavigationAdapter = {
    push,
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => `https://app.multica.ai${p}`,
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <NavigationProvider value={adapter}>
        <ResearchProjectRenderContextProvider projectId={projectId}>
          <RichContent content={content} />
        </ResearchProjectRenderContextProvider>
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

async function link(name: string) {
  return screen.findByRole("link", { name });
}

it("opens the producing run and its complete output from an omitted figure", async () => {
  api.listTasksByIssue.mockResolvedValue([
    { id: TWIN_A, issue_id: ENTRY, status: "completed", result: { output: "Another run" } },
    { id: TWIN_B, issue_id: ENTRY, status: "completed", result: { output: "Before\n\n```svg\n<svg/>\n```\n\nAfter" } },
  ]);
  api.listTaskMessages.mockResolvedValue([]);
  renderContent(`Before\n\n[Figure omitted](mention://run/${ENTRY}/${TWIN_B})\n\nAfter`);

  fireEvent.click(screen.getByRole("button", { name: "Figure omitted" }));
  expect(await screen.findByRole("dialog", { name: TWIN_B })).toBeInTheDocument();
  expect(api.listTasksByIssue).toHaveBeenCalledWith(ENTRY);
  expect(api.listTaskMessages).toHaveBeenCalledWith(TWIN_B);
  expect(screen.getByText("<svg/>", { exact: false })).toBeInTheDocument();
});

it("renders three native figure cards in a settled reply over 8,000 characters", async () => {
  const track = '<v-track label="Progress" spans="0.1-0.5"></v-track>\n';
  const card = "```viz\n<v-tracks>\n" + track.repeat(60) + "</v-tracks>\n```";
  const content = ["Overview", card, card, card].join("\n\n");
  expect(content.length).toBeGreaterThan(8000);
  const { container } = renderContent(content);
  await waitFor(() => expect(container.querySelectorAll("[data-viz-block] iframe")).toHaveLength(3));
});

describe("Tree node references", () => {
  it("opens the exact node with or without a backing issue, keeping issue mentions separate", async () => {
    renderContent(`See node ${TWIN_A}, [unlinked](mention://node/${TWIN_B}) and [issue](mention://issue/${ENTRY}).`);
    const linked = await link(`node ${TWIN_A}`);
    expect(linked).toHaveClass("inline-reference", "align-middle", "inline-flex");
    expect(api.getProjectTree).toHaveBeenCalledWith(PROJECT);
    fireEvent.click(linked);
    expect(push).toHaveBeenLastCalledWith(`/acme/projects/${PROJECT}?view=tree&node=${TWIN_A}`);
    fireEvent.click(await link("unlinked"));
    expect(push).toHaveBeenLastCalledWith(`/acme/projects/${PROJECT}?view=tree&node=${TWIN_B}`);
    fireEvent.click(await link("issue"));
    expect(push).toHaveBeenLastCalledWith(`/acme/issues/${ENTRY}`);
  });

  it("links a retired reference directly to the survivor and ignores unresolved redirects", async () => {
    api.getProjectTree.mockResolvedValue({
      nodes: [entity(ENTRY)],
      redirects: [{ node_id: TWIN_A, resolved_id: ENTRY }, { node_id: TWIN_B, resolved_id: null }],
    });
    const { container } = renderContent(`node ${TWIN_A} and node ${TWIN_B}`);
    fireEvent.click(await link(`node ${TWIN_A}`));
    expect(push).toHaveBeenCalledWith(`/acme/projects/${PROJECT}?view=tree&node=${ENTRY}`);
    expect(container.querySelectorAll("a")).toHaveLength(1);
  });

  it("leaves unknown and out-of-scope nodes as text", async () => {
    api.getProjectTree.mockResolvedValue({ nodes: [
      entity(TWIN_A, OTHER_PROJECT), { ...entity(TWIN_B), workspace_id: "elsewhere" }, entity(ENTRY),
    ] });
    const text = `node ${TWIN_A}, node ${TWIN_B}, node ${OTHER_PROJECT}, node ${ENTRY}`;
    const { container } = renderContent(text);
    await link(`node ${ENTRY}`);
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(container.textContent).toBe(text);
  });

  it("does not look up nodes without a project", () => {
    const { container } = renderContent(`node ${ENTRY}`, null);
    expect(container.querySelector("a")).toBeNull();
    expect(api.getProjectTree).not.toHaveBeenCalled();
  });
});

describe("consensus references", () => {
  it("opens the matching entry in its project", async () => {
    renderContent(`Relies on consensus ${ENTRY}.`);
    const anchor = await link(`consensus ${ENTRY}`);
    expect(anchor.getAttribute("href")).toBe(`/acme/projects/${PROJECT}?view=consensus&entity=${ENTRY}`);
    fireEvent.click(anchor);
    expect(push).toHaveBeenCalledWith(`/acme/projects/${PROJECT}?view=consensus&entity=${ENTRY}`);
  });

  it("resolves a unique short id to the full entry", async () => {
    renderContent("Relies on consensus 4c59f621.");
    const anchor = await link("consensus 4c59f621");
    expect(anchor).toHaveClass("inline-reference", "align-middle", "inline-flex");
    expect(anchor.getAttribute("href")).toContain(`entity=${ENTRY}`);
  });

  // Each miss is asserted after a resolvable reference in the same text has
  // become a link, so the data has arrived and "no link" is a real answer.
  it("keeps an ambiguous short id as plain text", async () => {
    const { container } = renderContent("Relies on consensus abcdef01 and consensus 4c59f621.");
    await link("consensus 4c59f621");
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(container.textContent).toContain("consensus abcdef01 and");
  });

  it("keeps an unknown or foreign entry as plain text, without its details", async () => {
    api.getProjectConsensus.mockResolvedValue({ entities: [entity(ENTRY, OTHER_PROJECT), entity(TWIN_B)], edges: [] });
    const { container } = renderContent(`See consensus ${ENTRY}, consensus ${TWIN_A} and consensus ${TWIN_B}.`);
    await link(`consensus ${TWIN_B}`);
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(container.textContent).toBe(`See consensus ${ENTRY}, consensus ${TWIN_A} and consensus ${TWIN_B}.`);
    expect(container.innerHTML).not.toContain("Entry 4c59");
  });

  it("keeps the text and fetches nothing outside a project", () => {
    const { container } = renderContent(`See consensus ${ENTRY}.`, null);
    expect(container.querySelector("a")).toBeNull();
    expect(container.textContent).toBe(`See consensus ${ENTRY}.`);
    expect(api.getProjectConsensus).not.toHaveBeenCalled();
  });

  it("keeps the text when the viewer cannot read the project", async () => {
    api.getProjectConsensus.mockRejectedValue(new Error("403"));
    const { container } = renderContent(`See consensus ${ENTRY}.`);
    await waitFor(() => expect(api.getProjectConsensus).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(container.querySelector("a")).toBeNull();
  });
});

describe("report references", () => {
  it("opens the exact status and final report when both share a version", async () => {
    renderContent("Compare status report v3 with final report v3.");
    const status = await link("status report v3");
    expect(status).toHaveClass("inline-reference", "align-middle", "inline-flex");
    const final = await link("final report v3");
    expect(status.getAttribute("href")).toBe(`/acme/projects/${PROJECT}?view=reports&report=status-3`);
    expect(final.getAttribute("href")).toBe(`/acme/projects/${PROJECT}?view=reports&report=final-3`);
    fireEvent.click(final);
    expect(push).toHaveBeenLastCalledWith(`/acme/projects/${PROJECT}?view=reports&report=final-3`);
    fireEvent.click(status);
    expect(push).toHaveBeenLastCalledWith(`/acme/projects/${PROJECT}?view=reports&report=status-3`);
  });

  it("keeps a report that was never saved as plain text", async () => {
    const { container } = renderContent("See final report v4, not status report v4.");
    await link("status report v4");
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(container.textContent).toBe("See final report v4, not status report v4.");
  });

  it("leaves code and existing links untouched", async () => {
    const { container } = renderContent("`status report v3` and [final report v3](https://example.com/x)");
    expect(container.querySelector("code")?.textContent).toBe("status report v3");
    expect(container.querySelector("a")?.getAttribute("href")).toBe("https://example.com/x");
    expect(container.querySelectorAll("a")).toHaveLength(1);
  });
});
