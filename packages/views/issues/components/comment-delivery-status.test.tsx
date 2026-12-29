import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { issueKeys } from "@multica/core/issues/queries";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { CommentDeliveryStatus } from "./comment-delivery-status";

const listTasksByIssue = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { listTasksByIssue } }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1" }),
  useWorkspacePaths: () => ({ agentDetail: (id: string) => `/acme/agents/${id}` }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children }: { href: string; children: ReactNode }) => <a href={href}>{children}</a>,
}));

const entry: TimelineEntry = {
  type: "comment", id: "c-1", actor_type: "member", actor_id: "me",
  content: "please look", created_at: "2026-12-28T00:00:00Z",
};

// `saved` is what the create response left in the cache; omit it for a reload.
function show({ saved, agentExpected = true, patch = {} }: {
  saved?: unknown; agentExpected?: boolean; patch?: Partial<TimelineEntry>;
} = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(workspaceKeys.agents("ws-1"), [{ id: "a-1", name: "PM", owner_id: "someone" }]);
  if (saved !== undefined) client.setQueryData(issueKeys.commentTriggerOutcomes("c-1"), saved);
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <CommentDeliveryStatus issueId="i-1" entry={{ ...entry, ...patch }} agentExpected={agentExpected} />
    </QueryClientProvider>,
  );
}

const outcome = (status: string, reason_code = status) => [
  { target_type: "agent", target_id: "a-1", status, reason_code },
];

// State rules live in core/issues/comment-delivery.test.ts.
describe("CommentDeliveryStatus", () => {
  beforeEach(() => listTasksByIssue.mockReset().mockResolvedValue([]));

  it.each([
    ["queued", "Queued"],
    ["coalesced", "Added to a queued run"],
    ["deferred", "Waiting to run later"],
  ])("shows a %s outcome right after sending", async (status, copy) => {
    show({ saved: outcome(status) });
    expect(await screen.findByText(copy)).toBeInTheDocument();
    expect(screen.getByText("PM")).toBeInTheDocument();
  });

  it("says a refused comment is saved but started nothing", async () => {
    show({ saved: outcome("blocked", "invocation_not_allowed") });
    fireEvent.click(await screen.findByRole("button", { name: "PM · Not started · No permission" }));
    expect(screen.getByText("The comment is saved, but it didn't start this target.")).toBeInTheDocument();
    expect(screen.queryByText("Queued")).not.toBeInTheDocument();
  });

  it("reads the run after a reload", async () => {
    listTasksByIssue.mockResolvedValue([
      { id: "t", agent_id: "a-1", status: "running", trigger_comment_id: "c-1", created_at: "2026-12-28T00:00:01Z" },
    ]);
    show();
    expect(await screen.findByText("Running")).toBeInTheDocument();
  });

  it("uses outcomes the server kept on the timeline entry", async () => {
    show({ patch: { trigger_outcomes: outcome("blocked", "runtime_offline") } });
    expect(await screen.findByText("Runtime offline")).toBeInTheDocument();
  });

  it("stays neutral when nothing is recorded", async () => {
    show();
    expect(screen.queryByText(/no agent run recorded/)).not.toBeInTheDocument();
    expect(await screen.findByText("Saved · no agent run recorded")).toBeInTheDocument();
  });

  it("adds nothing to notes or to talk between people", async () => {
    const note = show({ patch: { content: "/note for later" } });
    const people = show({ agentExpected: false });
    await vi.waitFor(() => expect(listTasksByIssue).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(note.container).toBeEmptyDOMElement();
    expect(people.container).toBeEmptyDOMElement();
  });
});
