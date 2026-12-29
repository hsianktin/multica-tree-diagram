import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { CommentTriggerPreviewAgent } from "@multica/core/types";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { renderWithI18n as renderI18n } from "../../test/i18n";
import { CommentTriggerChips } from "./comment-trigger-chips";

vi.mock("@multica/core/agents", () => ({
  useAgentPresenceDetail: () => ({ availability: "online", workload: "idle" }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1" }),
  useWorkspacePaths: () => ({ agentDetail: (id: string) => `/acme/agents/${id}` }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => <a href={href}>{children}</a>,
}));

vi.mock("../../common/actor-avatar", () => ({
  AgentStatusDot: () => <span data-testid="status-dot" />,
}));

// `visible` is the Agent list the server already lets this user see.
function renderWithI18n(ui: ReactElement, visible: { id: string; name: string; owner_id: string }[] = []) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(workspaceKeys.agents("ws-1"), visible);
  return renderI18n(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const walt: CommentTriggerPreviewAgent = {
  id: "agent-1",
  name: "Walt",
  source: "issue_assignee",
  reason: "",
};

const bob: CommentTriggerPreviewAgent = {
  id: "agent-2",
  name: "Bob",
  source: "mention_agent",
  reason: "",
};

describe("CommentTriggerChips", () => {
  it("renders nothing without agents", () => {
    const { container } = renderWithI18n(
      <CommentTriggerChips agents={[]} suppressedAgentIds={new Set()} onToggle={vi.fn()} />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("renders a single agent as a full sentence and toggles on click", () => {
    const onToggle = vi.fn();
    renderWithI18n(
      <CommentTriggerChips agents={[walt]} suppressedAgentIds={new Set()} onToggle={onToggle} />,
    );

    const chip = screen.getByRole("button");
    expect(chip).toHaveTextContent("Will start when sent");
    expect(chip).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(chip);
    expect(onToggle).toHaveBeenCalledWith("agent-1");
  });

  it("dims a suppressed single agent into the skip state", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[walt]}
        suppressedAgentIds={new Set(["agent-1"])}
        onToggle={vi.fn()}
      />,
    );

    const chip = screen.getByRole("button");
    expect(chip).toHaveTextContent("Won't start this time");
    expect(chip).toHaveAttribute("aria-pressed", "true");
  });

  it("collapses several agents into a stack with an active count", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[walt, bob]}
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
    );

    expect(screen.getByRole("button")).toHaveTextContent("2 agents will start when sent");
  });

  it("counts only non-suppressed agents in the sentence", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[walt, bob]}
        suppressedAgentIds={new Set(["agent-2"])}
        onToggle={vi.fn()}
      />,
    );

    expect(screen.getByRole("button")).toHaveTextContent("1 agent will start when sent");
  });

  it("switches to the none-will-trigger state when every agent is suppressed", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[walt, bob]}
        suppressedAgentIds={new Set(["agent-1", "agent-2"])}
        onToggle={vi.fn()}
      />,
    );

    expect(screen.getByRole("button")).toHaveTextContent("No agents will start");
  });

  it("opens the popover on click and toggles a row", () => {
    const onToggle = vi.fn();
    renderWithI18n(
      <CommentTriggerChips
        agents={[walt, bob]}
        suppressedAgentIds={new Set()}
        onToggle={onToggle}
      />,
    );

    fireEvent.click(screen.getByRole("button"));

    const row = screen.getByRole("button", { name: /Bob/ });
    expect(row).toHaveTextContent("Bob");
    fireEvent.click(row);
    expect(onToggle).toHaveBeenCalledWith("agent-2");
  });

  it("names a blocked mention with an error reason instead of a count", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[]}
        blocked={[
          {
            target_type: "agent",
            target_id: "deadbeef-0001",
            status: "blocked",
            reason_code: "invocation_not_allowed",
          },
        ]}
        draftContent="[@Go](mention://agent/deadbeef-0001) hi"
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
    );

    // The name the user typed (not a "1 mention won't trigger" count) plus the
    // short reason, which must not assert a permission cause the server never
    // gave: invocation_not_allowed also covers an unresolved id (MUL-5548).
    expect(screen.getByText("Go")).toBeInTheDocument();
    expect(screen.getByText("Not found or no permission")).toBeInTheDocument();
    expect(screen.queryByText(/won't trigger/i)).not.toBeInTheDocument();
  });

  it("falls back to the reason alone when the label can't be correlated", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[]}
        blocked={[
          {
            target_type: "agent",
            target_id: "deadbeef-0001",
            status: "blocked",
            reason_code: "invocation_not_allowed",
          },
        ]}
        // No matching mention markup for the blocked target → no label available.
        draftContent="plain text"
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
    );

    expect(screen.getByText("Not found or no permission")).toBeInTheDocument();
    expect(screen.queryByText("Go")).not.toBeInTheDocument();
  });

  it("renders one named chip per blocked mention", () => {
    renderWithI18n(
      <CommentTriggerChips
        agents={[]}
        blocked={[
          { target_type: "agent", target_id: "deadbeef-0001", status: "blocked", reason_code: "invocation_not_allowed" },
          { target_type: "squad", target_id: "cafef00d-0002", status: "blocked", reason_code: "runtime_offline" },
        ]}
        draftContent="[@Go](mention://agent/deadbeef-0001) [@Ops](mention://squad/cafef00d-0002)"
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
    );

    expect(screen.getByText("Go")).toBeInTheDocument();
    expect(screen.getByText("Not found or no permission")).toBeInTheDocument();
    expect(screen.getByText("Ops")).toBeInTheDocument();
    expect(screen.getByText("Runtime offline")).toBeInTheDocument();
  });
});


describe("scheduled comment input", () => {
  it("announces its scheduled time instead of an immediate start", () => {
    renderWithI18n(<CommentTriggerChips agents={[{ ...walt, run_at: "2026-11-01T17:00:00Z" }]} suppressedAgentIds={new Set()} onToggle={vi.fn()} />);
    expect(screen.getByRole("button", { name: /Scheduled for/ })).toBeInTheDocument();
    expect(screen.queryByText("Will start when sent")).not.toBeInTheDocument();
  });
  it("shows an invalid-schedule alert", () => {
    renderWithI18n(<CommentTriggerChips agents={[]} scheduleError="Schedule must be in the future" suppressedAgentIds={new Set()} onToggle={vi.fn()} />);
    expect(screen.getByRole("alert")).toHaveTextContent("Schedule must be in the future");
  });
});

describe("preview status", () => {
  const show = (status: "idle" | "loading" | "error" | "ready", agents = [] as CommentTriggerPreviewAgent[]) =>
    renderWithI18n(
      <CommentTriggerChips status={status} agents={agents} suppressedAgentIds={new Set()} onToggle={vi.fn()} />,
    );

  it("says nobody will start only once the check has answered", () => {
    show("ready");
    expect(screen.getByRole("status")).toHaveTextContent("No agent will start");
  });

  it.each([
    ["loading", "Checking who will start…"],
    ["error", "Couldn't check who will start"],
  ] as const)("does not present %s as nobody", (status, copy) => {
    show(status);
    expect(screen.getByRole("status")).toHaveTextContent(copy);
    expect(screen.queryByText("No agent will start")).not.toBeInTheDocument();
  });

  it("stays silent for an empty or note draft", () => {
    show("idle");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("flags a listed agent as being rechecked and keeps it skippable", () => {
    show("loading", [walt]);
    expect(screen.getByRole("status")).toHaveTextContent("Rechecking…");
    expect(screen.getByRole("button")).toBeEnabled();
  });

  it.each([
    ["loading", "Rechecking…"],
    ["error", "Couldn't check who will start"],
  ] as const)("flags a listed refusal while %s", (status, copy) => {
    renderWithI18n(
      <CommentTriggerChips
        status={status}
        agents={[]}
        blocked={[{ target_type: "agent", target_id: "a-9", status: "blocked", reason_code: "runtime_offline" }]}
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
    );
    expect(screen.getByText("Runtime offline")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(copy);
  });

  it("keeps the skip menu open while a recheck comes and goes", () => {
    const client = new QueryClient();
    const at = (status: "ready" | "loading") => (
      <QueryClientProvider client={client}>
        <CommentTriggerChips status={status} agents={[walt, bob]} suppressedAgentIds={new Set()} onToggle={vi.fn()} />
      </QueryClientProvider>
    );
    const view = renderI18n(at("ready"));
    fireEvent.click(screen.getByRole("button"));
    view.rerender(at("loading"));
    expect(screen.getByRole("button", { name: /Bob/ })).toBeInTheDocument();
    view.rerender(at("ready"));
    expect(screen.getByRole("button", { name: /Bob/ })).toBeInTheDocument();
  });

  it("shows a confirmed list without a note", () => {
    show("ready", [walt]);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("keeps the last known agents beside a failed recheck", () => {
    show("error", [walt]);
    expect(screen.getByRole("button")).toHaveTextContent("Will start when sent");
    expect(screen.getByRole("status")).toHaveTextContent("Couldn't check who will start");
  });
});

describe("an ordinary comment refused by the assignee", () => {
  const show = (visible: { id: string; name: string; owner_id: string }[]) =>
    renderWithI18n(
      <CommentTriggerChips
        status="ready"
        agents={[]}
        blocked={[{ target_type: "agent", target_id: "a-9", status: "blocked", reason_code: "invocation_not_allowed" }]}
        draftContent="plain text"
        suppressedAgentIds={new Set()}
        onToggle={vi.fn()}
      />,
      visible,
    );

  it("names a visible assignee and asks for access for this member only", () => {
    show([{ id: "a-9", name: "Private PM", owner_id: "someone" }]);
    const chip = screen.getByRole("button", { name: "Private PM won't be triggered — No permission" });
    fireEvent.click(chip);
    expect(screen.getByText(/add just you: Access → Specific people/)).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("points the owner at the existing access settings", () => {
    show([{ id: "a-9", name: "Private PM", owner_id: "me" }]);
    fireEvent.click(screen.getByRole("button"));
    expect(screen.getByRole("link", { name: "Open access settings" })).toHaveAttribute(
      "href",
      "/acme/agents/a-9?view=access",
    );
  });

  it("does not reveal the id of a target this user cannot see", () => {
    const { container } = show([]);
    fireEvent.click(screen.getByRole("button", { name: "Not found or no permission" }));
    expect(container.ownerDocument.body.innerHTML).not.toContain("a-9");
  });
});
