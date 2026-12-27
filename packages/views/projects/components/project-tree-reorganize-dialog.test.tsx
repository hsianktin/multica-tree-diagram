import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import { ApiClient } from "@multica/core/api/client";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { issueKeys } from "@multica/core/issues/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { renderWithI18n } from "../../test/i18n";
import { ProjectTreeReorganizeDialog } from "./project-tree-reorganize-dialog";

// Destination rules have their matrix in tree-reorganize-model.test.ts and the
// response drift matrix lives in core's schema.test.ts. This suite drives the
// dialog through the real ApiClient (only fetch is stubbed): confirmation,
// each action's success and focus, cache refresh, failure and the picker.

const time = "2026-12-14T00:00:00Z";
// root ─┬─ theme ── child
//       ├─ other
//       └─ bare            (child and bare have no linked issue)
const tree = PropositionTreeSchema.parse({
  nodes: [
    ["root", null, "Root claim", "issue-root"], ["theme", "root", "Broad theme", "issue-theme"],
    ["child", "theme", "Small task", null], ["other", "root", "Other theme", "issue-other"],
    ["bare", "root", "Bare idea", null],
  ].map(([id, parent, title, issue]) => ({
    id, parent_node_id: parent, project_id: "p", workspace_id: "ws", title, issue_id: issue,
    status: "running", relation_type: "SUBSET", created_at: time, updated_at: time,
  })),
});
const node = (id: string) => tree.nodes.find((candidate) => candidate.id === id)!;

function respond(body: unknown, status = 200) {
  vi.mocked(fetch).mockResolvedValueOnce(new Response(JSON.stringify(body), {
    status, headers: { "Content-Type": "application/json" },
  }));
}
const sent = () => JSON.parse(String(vi.mocked(fetch).mock.calls[0]![1]?.body));

function open(id: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  client.setQueryData(projectKeys.tree("ws", "p"), tree);
  client.setQueryData(issueKeys.list("ws"), []);
  const onDone = vi.fn();
  const onClose = vi.fn();
  renderWithI18n(
    <QueryClientProvider client={client}>
      <ProjectTreeReorganizeDialog wsId="ws" projectId="p" tree={tree} node={node(id)} onClose={onClose} onDone={onDone} />
    </QueryClientProvider>,
  );
  const issuesRefreshed = () => client.getQueryState(issueKeys.list("ws"))?.isInvalidated;
  const treeRefreshed = () => client.getQueryState(projectKeys.tree("ws", "p"))?.isInvalidated;
  return { onDone, onClose, issuesRefreshed, treeRefreshed };
}

const destinations = () => within(screen.getByRole("radiogroup", { name: "Destination" }));
function choose(action: RegExp, destination: string) {
  fireEvent.click(screen.getByRole("radio", { name: action }));
  fireEvent.click(destinations().getByRole("radio", { name: new RegExp(`^${destination}`) }));
  fireEvent.click(screen.getByRole("button", { name: "Review" }));
}

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn());
  setApiInstance(new ApiClient("https://api.test"));
});
afterEach(() => vi.unstubAllGlobals());

it("moves a node after confirmation and focuses the moved node", async () => {
  respond({ action: "move", node_id: "child", target_id: "other", issue_id: null });
  const { onDone, treeRefreshed, issuesRefreshed } = open("child");
  // Its own subtree and current parent are never offered.
  expect(destinations().queryByRole("radio", { name: /Small task/ })).toBeNull();
  expect(destinations().queryByRole("radio", { name: /Broad theme/ })).toBeNull();
  expect(screen.getByRole("button", { name: "Review" })).toBeDisabled();
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "AND" } });
  choose(/^Move/, "Other theme");
  expect(screen.getByText("Move “Small task” under “Other theme”?")).toBeVisible();
  expect(screen.getByText("No evidence is deleted and no work is started.")).toBeVisible();
  expect(fetch).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Move node" }));
  await waitFor(() => expect(onDone).toHaveBeenCalledWith("child"));
  expect(String(vi.mocked(fetch).mock.calls[0]![0])).toBe("https://api.test/api/projects/p/tree/reorganize");
  expect(sent()).toEqual({ action: "move", node_id: "child", target_id: "other", relation_type: "AND" });
  expect(treeRefreshed()).toBe(true);
  expect(issuesRefreshed()).toBe(false);
});

// Regression (DEMO1-2870 review): the server returns the retained source
// issue when a linked node is merged; that is success, not drift.
it.each([
  ["a linked node, refreshing issues it reparented", "issue-theme", true],
  ["an unlinked node", null, false],
] as const)("merges %s and focuses the survivor", async (_, issueId, refreshesIssues) => {
  respond({ action: "merge", node_id: "theme", target_id: "other", issue_id: issueId });
  const { onDone, issuesRefreshed, treeRefreshed } = open("theme");
  choose(/^Merge/, "Other theme");
  expect(screen.getByText(/absorbs its history, evidence and 1 child/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Merge nodes" }));
  await waitFor(() => expect(onDone).toHaveBeenCalledWith("other"));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(sent()).toEqual({ action: "merge", node_id: "theme", target_id: "other" });
  expect(treeRefreshed()).toBe(true);
  expect(issuesRefreshed()).toBe(refreshesIssues);
});

it("converts to an issue only under a destination with a linked issue", async () => {
  respond({ action: "demote", node_id: "child", target_id: "other", issue_id: "issue-new" });
  const { onDone, issuesRefreshed } = open("child");
  fireEvent.click(screen.getByRole("radio", { name: /Convert to issue/ }));
  // The server refuses targets without an issue (409), so none is offered.
  expect(destinations().queryByRole("radio", { name: /Bare idea/ })).toBeNull();
  expect(screen.getByText(/1 node without a linked issue is hidden/)).toBeVisible();
  fireEvent.click(destinations().getByRole("radio", { name: /^Other theme/ }));
  fireEvent.click(screen.getByRole("button", { name: "Review" }));
  fireEvent.click(screen.getByRole("button", { name: "Convert to issue" }));
  await waitFor(() => expect(onDone).toHaveBeenCalledWith("other"));
  expect(sent()).toEqual({ action: "demote", node_id: "child", target_id: "other" });
  expect(issuesRefreshed()).toBe(true);
});

it("shows the server's reason, keeps the dialog open and lets the user pick again", async () => {
  respond({ error: "target is closed" }, 409);
  const { onDone, onClose, treeRefreshed } = open("theme");
  choose(/Convert to issue/, "Other theme");
  fireEvent.click(screen.getByRole("button", { name: "Convert to issue" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("The server rejected this change: target is closed");
  expect(onDone).not.toHaveBeenCalled();
  expect(onClose).not.toHaveBeenCalled();
  expect(treeRefreshed()).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByRole("radiogroup", { name: "Destination" })).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("uses a generic message when the response does not match the request", async () => {
  respond({ action: "demote", node_id: "theme", target_id: "other", issue_id: null });
  const { onDone } = open("theme");
  choose(/Convert to issue/, "Other theme");
  fireEvent.click(screen.getByRole("button", { name: "Convert to issue" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not reorganize the tree.");
  expect(onDone).not.toHaveBeenCalled();
});

it("clears a selection the filter hides, so Review never submits an unseen destination", () => {
  open("child");
  const review = screen.getByRole("button", { name: "Review" });
  fireEvent.click(destinations().getByRole("radio", { name: /^Other theme/ }));
  expect(review).toBeEnabled();
  const search = screen.getByRole("searchbox");
  // A filter that still shows the pick keeps it.
  fireEvent.change(search, { target: { value: "other" } });
  expect(destinations().getByRole("radio", { name: /^Other theme/ })).toBeChecked();
  fireEvent.change(search, { target: { value: "no such node" } });
  expect(screen.getByText("No node can receive this change.")).toBeVisible();
  expect(review).toBeDisabled();
  // Clearing the filter does not silently bring the old pick back.
  fireEvent.change(search, { target: { value: "" } });
  expect(destinations().getByRole("radio", { name: /^Other theme/ })).not.toBeChecked();
  expect(review).toBeDisabled();
});

it("refuses to reorganize the root", () => {
  const { onClose } = open("root");
  expect(screen.getByRole("alert")).toHaveTextContent("The root node cannot be moved, merged or converted.");
  expect(screen.queryByRole("radiogroup")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(onClose).toHaveBeenCalled();
});
