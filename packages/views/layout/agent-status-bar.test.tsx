import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { agentQuotaOptions, agentTaskSnapshotOptions, agentWaitingEventsOptions } from "@multica/core/agents";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type { AgentWaitingEvent } from "@multica/core/api/schemas";
import type { Agent, AgentTask, AgentQuotaResponse } from "@multica/core/types";
import { ANTIGRAVITY_QUOTA_KEY, STEPFUN_QUOTA_KEY, quotaAccountKey } from "@multica/core/workspace/features";
import { agentListOptions } from "@multica/core/workspace/queries";
import { computeListOptions, ComputeJobSchema, type ComputeJob } from "@multica/core/compute";
import { renderWithI18n } from "../test/i18n";
import { AgentStatusBar } from "./agent-status-bar";
import { HomeResourceWaits } from "../home/running-tasks";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-test",
}));

const bridge: AgentQuotaResponse = {
  configured: true,
  source: "bridge",
  fetched_at: null,
  accounts: [{
    provider: "codex",
    name: "Codex",
    kind: "subscription",
    read_at: null,
    windows: [{ name: "5 hours", used: 66, remaining: 34, resets_at: null }],
  }],
};

const workspaceRef = vi.hoisted(() => ({
  current: { settings: {} as Record<string, unknown> },
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    computeJob: (id: string) => `/compute?job=${id}`,
    projectDetail: (id: string) => `/projects/${id}`,
    issueDetail: (id: string) => `/issues/${id}`,
    chatSession: (id: string) => `/chat?session=${id}`,
  }),
  useCurrentWorkspace: () => workspaceRef.current,
}));
vi.mock("../navigation", () => ({
  AppLink: ({ children, href, ...props }: React.AnchorHTMLAttributes<HTMLAnchorElement>) => <a href={href} {...props}>{children}</a>,
}));

function renderStatusBar(
  quota: AgentQuotaResponse,
  jobs: ComputeJob[] = [],
  settings: Record<string, unknown> = {},
  waits: AgentWaitingEvent[] = [],
) {
  workspaceRef.current = { settings };
  const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  queryClient.setQueryData(agentQuotaOptions("ws-test").queryKey, quota);
  queryClient.setQueryData(agentTaskSnapshotOptions("ws-test").queryKey, []);
  queryClient.setQueryData(agentWaitingEventsOptions("ws-test").queryKey, { rows: waits, partial: false });
  queryClient.setQueryData(agentListOptions("ws-test").queryKey, []);
  queryClient.setQueryData(runtimeListOptions("ws-test").queryKey, []);
  queryClient.setQueryData(computeListOptions("ws-test", { activeOnly: true }).queryKey, { hosts: [], jobs });
  renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <AgentStatusBar />
    </QueryClientProvider>,
    { locale: "zh-Hans" },
  );
  return queryClient;
}

it("keeps healthy and unlimited quota readings in the detail panel at every width", async () => {
  renderStatusBar({
    ...bridge,
    providers: {
      stepfun: {
        configured: true,
        fetched_at: null,
        usage: {
          total: 5000, used: 0.0016, remaining: 4999.9984, unlimited: false,
          cost_currency: "CNY", period_key: "total", total_calls: 6, success_calls: 6, failed_calls: 0,
        },
      },
      antigravity: {
        configured: true, fetched_at: null,
        groups: [{ name: "Gemini Models", windows: [
          { id: "g", name: "Five", window: "5h", remaining: 100, resets_at: null },
        ] }],
      },
    },
  });

  const bar = screen.getByTestId("agent-status-bar");
  expect(bar.textContent).toBe("");
  expect(bar).not.toHaveTextContent("所有智能体空闲");
  expect(screen.queryByTestId("agent-quota-chip")).toBeNull();
  expect(screen.queryByTestId("stepfun-quota-chip")).toBeNull();
  expect(screen.queryByTestId("antigravity-quota-chip")).toBeNull();
  fireEvent.click(bar);
  expect(await screen.findByTestId("agent-quota-section")).toHaveTextContent("已用 66%");
  expect(screen.getByRole("meter", { name: "Codex 5 hours" })).toHaveAttribute("aria-valuenow", "66");
  expect(screen.getByTestId("stepfun-quota-detail")).toHaveAttribute("title", "周期：累计 · 调用：共 6 次，成功 6 次，失败 0 次 · 0.0016 / 5,000 CNY");
  expect(screen.getByTestId("stepfun-quota-detail")).toHaveTextContent("已用 <1%");
  expect(screen.getByTestId("antigravity-quota-section")).toHaveTextContent("已用 0%");
});

it("reveals quota only when low, then clears the indicator when it recovers", async () => {
  const client = renderStatusBar(bridge);
  const key = agentQuotaOptions("ws-test").queryKey;
  const account = bridge.accounts[0]!;
  const updated = { ...bridge, accounts: [{ ...account, windows: [
    { ...account.windows[0]!, remaining: 19, used: 81 },
  ] }] };
  act(() => { client.setQueryData(key, updated); });
  const meter = await screen.findByRole("meter", { name: "Codex 5 hours" });
  expect(meter).toHaveAttribute("aria-valuenow", "81");
  expect(meter.firstChild).toHaveStyle("transform: scaleX(0.81)");
  act(() => { client.setQueryData(key, bridge); });
  await waitFor(() => expect(screen.queryByTestId("agent-quota-chip")).toBeNull());
});

it("shows an exhausted cost quota and hides an unlimited one", async () => {
  const usage = { total: 50, used: 50, remaining: 0, unlimited: false, cost_currency: "USD", period_key: "total" };
  const provider = { configured: true, fetched_at: null, usage };
  const client = renderStatusBar({ ...bridge, providers: { stepfun: provider } });
  expect(screen.getByTestId("stepfun-quota-chip")).toHaveTextContent("已用 100%");
  act(() => {
    client.setQueryData(agentQuotaOptions("ws-test").queryKey, {
      ...bridge, providers: { stepfun: { ...provider, usage: { ...usage, unlimited: true } } },
    });
  });
  await waitFor(() => expect(screen.queryByTestId("stepfun-quota-chip")).toBeNull());
  fireEvent.click(screen.getByTestId("agent-status-bar"));
  expect(await screen.findByTestId("stepfun-quota-detail")).toHaveTextContent("无限制");
});

it("does not advertise idle offline agents or planned runs and keeps actionable waiting tasks", async () => {
  const client = renderStatusBar(bridge);
  const now = new Date().toISOString();
  const agent = (id: string) => ({ id, runtime_id: "r-" + id, archived_at: null }) as Agent;
  const task = (id: string, agentId: string, status: AgentTask["status"]) =>
    ({ id, agent_id: agentId, status, created_at: now }) as AgentTask;

  act(() => {
    client.setQueryData(agentListOptions("ws-test").queryKey, [agent("planned"), agent("working")]);
    client.setQueryData(agentTaskSnapshotOptions("ws-test").queryKey, [task("future", "planned", "deferred")]);
  });
  const bar = screen.getByTestId("agent-status-bar");
  await waitFor(() => expect(bar).not.toHaveTextContent(/排队中|离线|任务运行中/));
  act(() => {
    client.setQueryData(agentTaskSnapshotOptions("ws-test").queryKey, [
      task("future", "planned", "deferred"), task("now", "working", "queued"),
    ]);
  });
  await waitFor(() => expect(bar).toHaveTextContent("1 个排队中"));
  expect(bar).toHaveTextContent("1 个智能体离线");
  expect(bar).not.toHaveTextContent("0 个任务运行中");
});

it("counts only active compute and opens the owning node and job", async () => {
  const job = ComputeJobSchema.parse({
    id: "job-1234", project_id: "p", project_title: "Plan", node_id: "a", node_title: "Estimate",
    status: "running", workload: "simulation", progress: { done: 5, total: 10 },
  });
  const client = renderStatusBar(bridge, [job, { ...job, id: "other", status: "queued" }, { ...job, id: "done", status: "succeeded" }]);
  const bar = screen.getByTestId("agent-status-bar");
  expect(bar).toHaveTextContent("计算 · 2");
  fireEvent.click(bar);
  expect((await screen.findAllByRole("link", { name: "Plan · Estimate" }))[0]).toHaveAttribute("href", "/projects/p?view=tree&node=a");
  expect((await screen.findAllByRole("link", { name: /simulation.*50%/ }))[0]).toHaveAttribute("href", "/compute?job=job-1234");
  client.setQueryData(computeListOptions("ws-test", { activeOnly: true }).queryKey, { hosts: [], jobs: [{ ...job, status: "succeeded" }] });
  await waitFor(() => expect(bar).not.toHaveTextContent("计算 ·"));
});

it("shows Antigravity groups separately from bridge and StepFun, with missing reset times stated", async () => {
  renderStatusBar({
    ...bridge,
    providers: {
      stepfun: { configured: false, fetched_at: null },
      antigravity: {
        configured: true,
        fetched_at: new Date().toISOString(),
        groups: [
          {
            name: "Gemini Models",
            windows: [
              { id: "gemini-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 100, resets_at: "2026-12-15T05:11:40Z" },
              { id: "gemini-weekly", name: "Weekly Limit Remaining", window: "weekly", remaining: 12, resets_at: "2026-12-20T07:08:58Z" },
            ],
          },
          {
            name: "Claude and GPT models",
            windows: [
              { id: "3p-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 100, resets_at: null },
              { id: "3p-weekly", name: "Weekly Limit Remaining", window: "weekly", remaining: null, resets_at: null },
            ],
          },
        ],
      },
    },
  });

  const chip = screen.getByTestId("antigravity-quota-chip");
  const groups = screen.getAllByTestId("antigravity-quota-group");
  expect(groups.map((g) => g.textContent)).toEqual(["Gemini7d已用 88%", "Claude and GPT7d —"]);
  expect(chip.getAttribute("title")).toContain("Claude and GPT 5h: 已用 0% · 未报告重置时间");
  expect(screen.getAllByRole("meter")).toHaveLength(1);
  expect(screen.getByRole("meter", { name: "Gemini 7d" })).toHaveAttribute("aria-valuenow", "88");
  expect(screen.queryByTestId("agent-quota-chip")).toBeNull();

  fireEvent.click(screen.getByTestId("agent-status-bar"));
  const section = await screen.findByTestId("antigravity-quota-section");
  expect(section).toHaveTextContent("Gemini Models");
  expect(section).toHaveTextContent("Claude and GPT models");
  expect(section).toHaveTextContent("未报告重置时间");
  expect(section).toHaveTextContent("未知");
  expect(section).toHaveTextContent("已用 88%");
  expect(screen.getByTestId("agent-quota-section")).toHaveTextContent("已用 66%");
});

it("marks a stale Antigravity reading and states when none exists", () => {
  renderStatusBar({
    ...bridge,
    providers: {
      antigravity: {
        configured: true,
        fetched_at: "2026-12-15T00:00:00Z",
        stale: true,
        error: "agy usage timed out",
        groups: [{ name: "Gemini Models", windows: [{ id: "g", name: "Five", window: "5h", remaining: 50, resets_at: null }] }],
      },
    },
  });
  const chip = screen.getByTestId("antigravity-quota-chip");
  expect(chip).toHaveAttribute("data-stale", "true");
  expect(chip).toHaveTextContent("数据过期");
  expect(chip.getAttribute("title")).not.toContain("agy usage timed out");
});

it("marks a missing Antigravity window unknown and a left-out group stale", async () => {
  renderStatusBar({
    ...bridge,
    providers: {
      antigravity: {
        configured: true,
        fetched_at: new Date().toISOString(),
        stale: true,
        incomplete: true,
        error: "Gemini Models: no weekly window reported; Claude and GPT models has no value in the latest reading",
        groups: [
          {
            name: "Gemini Models",
            windows: [
              { id: "gemini-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 100, resets_at: null },
              { id: "", name: "Weekly Limit Remaining", window: "weekly", remaining: null, resets_at: null, missing: true },
            ],
          },
          {
            name: "Claude and GPT models",
            stale: true,
            read_at: new Date(Date.now() - 120_000).toISOString(),
            windows: [{ id: "3p-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 0, resets_at: null }],
          },
        ],
      },
    },
  });
  const chip = screen.getByTestId("antigravity-quota-chip");
  const groups = screen.getAllByTestId("antigravity-quota-group");
  // No balance means fully used. A missing balance stays unknown.
  expect(groups.map((g) => g.textContent)).toEqual(["Gemini7d ?", "Claude and GPT5h已用 100%"]);
  expect(groups[1]).toHaveAttribute("data-stale", "true");
  expect(chip).toHaveAttribute("data-stale", "true");
  expect(chip.getAttribute("title")).toContain("Gemini 7d: 未报告");
  expect(chip.getAttribute("title")).toContain("Claude and GPT: 最近一次读取中缺失");
  expect(chip.getAttribute("title")).not.toContain("no weekly window reported");

  fireEvent.click(screen.getByTestId("agent-status-bar"));
  const section = await screen.findByTestId("antigravity-quota-section");
  expect(section).toHaveTextContent("未报告");
  expect(section).toHaveTextContent("最近一次读取中缺失");
});

it("keeps a named Antigravity group with no values visible next to a sibling with data", async () => {
  renderStatusBar({
    ...bridge,
    providers: {
      antigravity: {
        configured: true,
        fetched_at: new Date().toISOString(),
        incomplete: true,
        error: "Claude and GPT models: no window values reported",
        groups: [
          {
            name: "Claude and GPT models",
            windows: [
              { id: "", name: "Five Hour Limit Remaining", window: "5h", remaining: null, resets_at: null, missing: true },
              { id: "", name: "Weekly Limit Remaining", window: "weekly", remaining: null, resets_at: null, missing: true },
            ],
          },
          {
            name: "Gemini Models",
            windows: [
              { id: "gemini-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 0, resets_at: "2026-12-15T05:11:40Z" },
              { id: "gemini-weekly", name: "Weekly Limit Remaining", window: "weekly", remaining: 50, resets_at: null },
            ],
          },
        ],
      },
    },
  });
  const chip = screen.getByTestId("antigravity-quota-chip");
  const groups = screen.getAllByTestId("antigravity-quota-group");
  // A fresh reading for one group must not hide an incomplete sibling.
  expect(groups.map((g) => g.textContent)).toEqual(["Claude and GPT5h ?7d ?", "Gemini5h已用 100%"]);
  expect(chip.getAttribute("title")).not.toContain("no window values reported");
  expect(chip.className).toContain("inline-flex");
  expect(chip.className).not.toContain("hidden");

  fireEvent.click(screen.getByTestId("agent-status-bar"));
  const section = await screen.findByTestId("antigravity-quota-section");
  expect(section).toHaveTextContent("Claude and GPT models");
  expect(section).toHaveTextContent("未报告");
});

it("omits Antigravity when no daemon reports it", () => {
  renderStatusBar({ ...bridge, providers: { antigravity: { configured: false, fetched_at: null } } });
  expect(screen.queryByTestId("antigravity-quota-chip")).toBeNull();
});

it("distinguishes a fractional balance from a genuinely exhausted window", async () => {
  renderStatusBar({
    ...bridge,
    providers: {
      antigravity: {
        configured: true,
        fetched_at: new Date().toISOString(),
        groups: [{
          name: "Gemini Models",
          windows: [
            { id: "g", name: "Five", window: "5h", remaining: 0.04, resets_at: null },
            { id: "w", name: "Weekly", window: "weekly", remaining: 0, resets_at: null },
          ],
        }],
      },
    },
  });
  const chip = screen.getByTestId("antigravity-quota-chip");
  expect(chip).toHaveTextContent("Gemini7d已用 100%");
  expect(chip.title).toContain("Gemini 5h: 已用 >99%");
  fireEvent.click(screen.getByTestId("agent-status-bar"));
  const section = await screen.findByTestId("antigravity-quota-section");
  expect(section).toHaveTextContent("已用 >99%");
  expect(section).toHaveTextContent("已用 100%");
});


it("hides quota sources selected off in workspace feature settings", async () => {
  renderStatusBar(
    {
      ...bridge,
      providers: {
        stepfun: { configured: true, fetched_at: null },
        antigravity: {
          configured: true,
          fetched_at: new Date().toISOString(),
          groups: [
            {
              name: "Gemini Models",
              windows: [{ id: "w1", name: "Five hour", window: "5h", remaining: 80, resets_at: null }],
            },
          ],
        },
      },
    },
    [],
    {
      features: {
        status_bar: {
          hidden_quota: [
            quotaAccountKey("codex", "Codex"),
            STEPFUN_QUOTA_KEY,
            ANTIGRAVITY_QUOTA_KEY,
          ],
        },
      },
    },
  );

  expect(screen.queryByTestId("agent-quota-chip")).not.toBeInTheDocument();
  expect(screen.queryByTestId("stepfun-quota-chip")).not.toBeInTheDocument();
  expect(screen.queryByTestId("antigravity-quota-chip")).not.toBeInTheDocument();
  expect(screen.getByTestId("agent-status-bar")).toBeVisible();
});

it("does not show missing or unlimited allowances as consumed or echo provider errors", async () => {
  const account = bridge.accounts[0]!;
  const window = account.windows[0]!;
  renderStatusBar({
    ...bridge,
    accounts: [
      { ...account, windows: [
        { ...window, remaining_missing: true, remaining: 0 },
        { ...window, unlimited: true },
      ] },
      { ...account, error: "account@example.invalid", windows: [] },
    ],
    providers: { stepfun: {
      configured: true, fetched_at: null, error: "account@example.invalid",
    } },
  });
  const bar = screen.getByTestId("agent-status-bar");
  fireEvent.click(bar);
  const details = await screen.findByTestId("agent-quota-section");
  expect(details).toHaveTextContent("未知");
  expect(details).toHaveTextContent("无限制");
  expect(document.body).not.toHaveTextContent("account@example.invalid");
  expect(screen.queryAllByRole("meter")).toHaveLength(0);
});


it("shows resource subscriptions and actual resource retries, excluding other hooks", async () => {
  renderStatusBar(bridge, [], {}, [
    { id: "sub", agent_id: "agent", issue_id: "issue", title: "Analysis", condition: { kind: "quota.available", provider: "codex", min_remaining: 20 } },
    { id: "retry", agent_id: "agent", issue_id: "issue", title: "Analysis", condition: { kind: "retry" }, retry_reason: "runtime_offline" },
    { id: "hook", agent_id: "agent", issue_id: "issue", title: "Hook", condition: { kind: "external.webhook" } },
  ]);
  const bar = screen.getByTestId("agent-status-bar");
  expect(bar).toHaveTextContent("资源等待 · 2");
  fireEvent.click(bar);
  expect(await screen.findByText("等待 Codex 额度（≥20%）")).toBeVisible();
  expect(screen.getByText("等待 Runtime 恢复")).toBeVisible();
  expect(screen.queryByText(/Hook/)).not.toBeInTheDocument();
});


function HomeWaitPanel({ project }: { project?: string }) {
  const [toggles, setToggles] = useState(new Set<string>());
  return <HomeResourceWaits project={project} toggles={toggles} toggle={(id) => setToggles((current) => {
    const next = new Set(current);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    return next;
  })} />;
}

function renderHomeWaits(rows: AgentWaitingEvent[], project?: string, partial = false) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  queryClient.setQueryData(agentWaitingEventsOptions("ws-test").queryKey, { rows, partial });
  queryClient.setQueryData(agentListOptions("ws-test").queryKey, []);
  queryClient.setQueryData(runtimeListOptions("ws-test").queryKey, []);
  renderWithI18n(<QueryClientProvider client={queryClient}><HomeWaitPanel project={project} /></QueryClientProvider>, { locale: "zh-Hans" });
  return queryClient;
}

it("collapses Home resource waits by default, respects project and links to Compute", async () => {
  renderHomeWaits([
    { id: "cap", agent_id: "agent", issue_id: "issue", project_id: "p1", since: new Date(Date.now() - 3_600_000).toISOString(), title: "Compute analysis", condition: { kind: "compute.capacity", host: "lab-b", min_cores: 4, min_memory_bytes: 4294967296 } },
    { id: "job", agent_id: "agent", issue_id: "issue", project_id: "p1", title: "Simulation", job_title: "Trajectory calculation", condition: { kind: "compute.finished", job_id: "job-1234" } },
    { id: "hook", agent_id: "agent", issue_id: "issue", project_id: "p1", title: "External Hook", condition: { kind: "external.webhook" } },
    { id: "other", agent_id: "agent", issue_id: "issue", project_id: "p2", title: "Other project", condition: { kind: "quota.available", provider: "codex" } },
  ], "p1");
  const toggle = screen.getByRole("button", { name: /资源等待/ });
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  expect(toggle).toHaveTextContent("最久 1h");
  fireEvent.click(toggle);
  expect(await screen.findByText(/等待 lab-b · 4 核 \/ 4.0 GiB/)).toBeVisible();
  expect(screen.getByText("等待计算作业 Trajectory calculation 完成")).toBeVisible();
  expect(screen.getByRole("link", {name: "打开计算作业"})).toHaveAttribute("href", "/compute?job=job-1234");
  expect(screen.queryByText(/External Hook|Other project/)).not.toBeInTheDocument();
});

it("retains the previous waits and reports a failed refresh", async () => {
  const row = { id: "wait", agent_id: "agent", issue_id: "issue", title: "Analysis", condition: { kind: "runtime.online", runtime_id: "runtime" } };
  const client = renderHomeWaits([row]);
  await act(async () => {
    await expect(client.fetchQuery({ ...agentWaitingEventsOptions("ws-test"), staleTime: 0, queryFn: async () => { throw new Error("500"); } })).rejects.toThrow("500");
  });
  expect(await screen.findByText(/等待状态暂时读不到/)).toBeVisible();
  expect(screen.getByRole("button", {name: /资源等待/})).toHaveTextContent("1");
  fireEvent.click(screen.getByRole("button", {name: /资源等待/}));
  expect(screen.getByText(/等待 Runtime runtime/)).toBeVisible();
});

it("displays partial resource waiting data without hiding valid records", async () => {
  renderHomeWaits([{ id: "valid", agent_id: "agent", issue_id: "issue", title: "Analysis", condition: { kind: "quota.available", provider: "codex", min_remaining: 20 } }], undefined, true);
  expect(screen.getByText("部分等待记录无法读取。")).toBeVisible();
  fireEvent.click(screen.getByRole("button", {name: /资源等待/}));
  expect(await screen.findByText("等待 Codex 额度（≥20%）")).toBeVisible();
});
