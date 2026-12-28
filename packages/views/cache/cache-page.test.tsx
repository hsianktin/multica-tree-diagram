// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { CachePredictionSnapshot } from "@multica/core/cache-prediction";
import { renderWithI18n } from "../test/i18n";
import { cachePredictionOptions } from "@multica/core/cache-prediction";
import { CacheIndicator, CachePage, pct } from "./cache-page";

vi.mock("@multica/core/api", () => ({
  api: {
    getCachePredictions: vi.fn(),
    listAgents: vi.fn().mockResolvedValue([{ id: "a", name: "Atlas" }]),
    getIssue: vi.fn().mockRejectedValue(new Error("unavailable")),
    getChatSession: vi.fn().mockRejectedValue(new Error("unavailable")),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => "/ws/issues/" + id,
    chatSession: (id: string) => "/ws/chat/" + id,
    cache: () => "/ws/cache",
  }),
}));
vi.mock("../navigation", () => ({
  AppLink: ({
    href,
    children,
  }: {
    href: string;
    children: React.ReactNode;
  }) => <a href={href}>{children}</a>,
}));
afterEach(cleanup);

const snapshot: CachePredictionSnapshot = {
  as_of: "2026-12-27T12:00:00Z",
  gap_basis: "last_request",
  measured_gap_bounds_seconds: [],
  models: [],
  sessions: [
    {
      session: "s1",
      issue: "i1",
      chat: "",
      agent_id: "a",
      path: { provider: "", model: "" },
      status: "running",
    },
    {
      session: "s2",
      issue: "",
      chat: "c1",
      agent_id: "a",
      path: { provider: "", model: "" },
      status: "unknown",
    },
  ],
};
function mount(node: React.ReactNode, data = snapshot) {
  vi.mocked(api.getCachePredictions).mockResolvedValue(data);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  renderWithI18n(
    <QueryClientProvider client={client}>{node}</QueryClientProvider>,
  );
  return client;
}

it("shows unknown instead of a zero forecast and filters by state", async () => {
  mount(<CachePage />);
  expect(await screen.findByText("Issue i1")).toBeVisible();
  expect(screen.getAllByText("Reuse probability unknown")).toHaveLength(2);
  fireEvent.change(screen.getByLabelText("State"), {
    target: { value: "running" },
  });
  expect(screen.queryByText("Chat c1")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Accuracy" }));
  expect(screen.getByText("No data yet")).toBeVisible();
});

it("loads the scoped indicator and shows the prediction explanation", async () => {
  mount(<CacheIndicator issue="i1" />);
  expect(await screen.findByText("Cache · Details")).toBeInTheDocument();
  expect(api.getCachePredictions).toHaveBeenCalledWith({
    issue: "i1",
    session: undefined,
  });
  fireEvent.click(screen.getByText("Cache · Details"));
  expect(
    await screen.findByText(
      "Prediction of reuse only; actual server cache state is unavailable.",
    ),
  ).toBeVisible();
});

it("labels prior-based forecasts and queries the specific chat", async () => {
  const path = { provider: "p", model: "m" };
  mount(<CacheIndicator session="c1" />, {
    ...snapshot,
    models: [
      {
        path,
        cells: [{ a: 0, b: 1, weight: 1, log_weight: 0 }],
        step: 0.125,
        curve: [],
        samples: 0,
        sessions: 0,
        effective_samples: 0,
        prior_only: true,
        prior_dominant: true,
        min_seconds: 0,
        max_seconds: 0,
        measured_gap_bins: [],
        measured_ratio_bins: [],
      },
    ],
    sessions: [
      {
        ...snapshot.sessions[1]!,
        path,
        status: "more_likely_reusable",
        last_request_at: new Date(Date.now() - 60_000).toISOString(),
        prediction: {
          p: 0.9,
          q: 1,
          confidence: 1,
          lower: 0.8,
          upper: 1,
          midpoint_seconds: [1800, 3600, 7200],
          outside_range: true,
        },
      },
    ],
  });
  const trigger = await screen.findByRole("button", {
    name: "Cache · Likely reusable",
  });
  fireEvent.click(trigger);
  expect(await screen.findByText(/Prior-dominated/)).toBeVisible();
  expect(screen.getByText(/Confidence 100%/)).toBeVisible();
  expect(api.getCachePredictions).toHaveBeenLastCalledWith({
    issue: undefined,
    session: "c1",
  });
});

it("keeps running sessions first, then recent sessions, with stable ties and missing dates last", async () => {
  const rows = Array.from({ length: 12 }, (_, i) => ({
    ...snapshot.sessions[0]!,
    issue: "",
    session: `session-${String(i).padStart(2, "0")}`,
    agent_id: i === 0 ? "missing-agent" : "a",
    path: {
      provider: "p",
      model: `model-${String(i === 11 ? 9 : i).padStart(2, "0")}`,
    },
    status: i === 0 ? "running" : "unknown",
    last_request_at:
      i === 11
        ? undefined
        : new Date(Date.UTC(2026, 11, 27, 0, i === 9 ? 10 : i)).toISOString(),
  }));
  const data: CachePredictionSnapshot = {
    ...snapshot,
    sessions: [...rows].reverse(),
    models: [
      {
        path: rows[9]!.path,
        cells: [],
        step: 0.125,
        curve: [],
        samples: 0,
        sessions: 0,
        effective_samples: 0,
        prior_only: true,
        prior_dominant: true,
        min_seconds: 0,
        max_seconds: 0,
        measured_gap_bins: [],
        measured_ratio_bins: [],
      },
    ],
  };
  const client = mount(<CachePage />, data);
  await screen.findByText("session-00");
  const order = () =>
    screen
      .getAllByRole("listitem")
      .map((row) => within(row).getByText(/^session-/).textContent);
  const expected = [0, 9, 10, 8, 7, 6, 5, 4, 3, 2].map(
    (i) => `session-${String(i).padStart(2, "0")}`,
  );
  expect(order()).toEqual(expected);
  expect(await screen.findByText(/model-09 · Atlas/)).toBeVisible();
  expect(screen.getByText(/model-00 · missing-agent/)).toBeVisible();
  act(() =>
    client.setQueryData(cachePredictionOptions("ws").queryKey, {
      ...data,
      sessions: rows,
    }),
  );
  expect(order()).toEqual(expected);
  fireEvent.click(screen.getByRole("button", { name: "Next" }));
  expect(order()).toEqual(["session-01", "session-11"]);
  fireEvent.change(screen.getByLabelText("State"), {
    target: { value: "unknown" },
  });
  expect(order()[0]).toBe("session-09");
  fireEvent.change(screen.getByLabelText("Model"), {
    target: { value: JSON.stringify(["p", "model-09"]) },
  });
  expect(order()).toEqual(["session-09", "session-11"]);
  cleanup();
  mount(<CacheIndicator issue="i1" />, data);
  fireEvent.click(
    await screen.findByRole("button", { name: "Cache · Details" }),
  );
  await screen.findByText(/model-00 · missing-agent/);
  expect(
    screen.getAllByText(/^model-/).map((el) => el.textContent?.split(" · ")[0]),
  ).toEqual(expected.map((name) => name.replace("session", "model")));
});

it("never rounds a non-extreme probability to certainty", () => {
  expect(
    [0, 0.000001, 0.000999, 0.001, 0.5, 0.999, 0.999001, 0.999999, 1].map(pct),
  ).toEqual([
    "0%",
    "<0.1%",
    "<0.1%",
    "0.1%",
    "50%",
    "99.9%",
    ">99.9%",
    ">99.9%",
    "100%",
  ]);
});

it("labels measured read ratio rows as non-overlapping gap intervals", async () => {
  mount(<CachePage />, {
    ...snapshot,
    measured_gap_bounds_seconds: [60, 300],
    models: [
      {
        path: { provider: "p", model: "m" },
        cells: [],
        step: 0.125,
        curve: [],
        samples: 3,
        sessions: 1,
        effective_samples: 1,
        prior_only: false,
        prior_dominant: false,
        min_seconds: 1,
        max_seconds: 600,
        measured_gap_bins: [
          [1, 1],
          [1, 1],
          [1, 1],
        ],
        measured_ratio_bins: [[1], [1], [1]],
      },
    ],
  });
  fireEvent.click(await screen.findByRole("button", { name: "Models" }));
  const table = screen.getAllByRole("table").at(-1)!;
  expect(
    within(table)
      .getAllByRole("rowheader")
      .map((row) => row.textContent),
  ).toEqual(["< 1m", "1m–5m", "≥ 5m"]);
});

it("keeps the daily error bar proportional below the label rounding limit", async () => {
  mount(<CachePage />, {
    ...snapshot,
    models: [
      {
        path: { provider: "p", model: "m" },
        cells: [],
        step: 0.125,
        curve: [],
        samples: 1,
        sessions: 1,
        effective_samples: 1,
        prior_only: false,
        prior_dominant: false,
        min_seconds: 1,
        max_seconds: 60,
        measured_gap_bins: [],
        measured_ratio_bins: [],
        calibration: {
          n: 1,
          brier: 0.0004,
          log_loss: 0.02,
          baseline_brier: 0.01,
          baseline_log_loss: 0.1,
          worse_than_baseline: false,
          p_bins: [[1, 0.98, 1]],
          q_bins: [[1, 1, 1]],
          daily: [{ day: "2026-12-27", n: 1, brier: 0.0004 }],
        },
      },
    ],
  });
  fireEvent.click(await screen.findByRole("button", { name: "Accuracy" }));
  const bar = screen.getByText("2026-12-27").nextElementSibling!
    .firstElementChild as HTMLElement;
  expect(bar.style.width).toBe("0.04%");
});
