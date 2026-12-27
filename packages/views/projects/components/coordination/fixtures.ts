/** Test data only. Raw rows in the shape the server sends. */
export const NOW = Date.UTC(2026, 11, 27, 12);
export const ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();

export const conversation = (id: string, extra: object = {}) => ({ id, kind: "issue", title: `Title ${id}`, depends_on: [], ...extra });
export const exchange = (id: string, from: string, to: string, state: string, minutes: number, extra: object = {}) => ({
  id, type: "request", kind: "review", from, to, at: ago(minutes), actor: { type: "agent", id: "x", name: "Ada" },
  state, state_since: ago(minutes), basis: "recorded", steps: [{ step: "sent", at: ago(minutes) }], ...extra,
});
export const response = (extra: object = {}) => ({
  as_of: ago(0), since: ago(1440), ledger_since: ago(99_999), mode: "development", truncated: false, restricted: false, total_conversations: 6,
  conversations: [
    conversation("pm", { kind: "manager" }), conversation("a", { identifier: "P-1" }), conversation("a1", { parent_id: "a" }),
    conversation("b", { depends_on: ["a"] }), conversation("me", { kind: "member", title: "Lin" }),
  ],
  exchanges: [
    exchange("n1", "a", "pm", "answered", 100),
    exchange("d1", "pm", "a", "no_run", 90, { type: "decision", kind: "request_changes", cause_id: "n1", next_action: "Rerun the pilot", comment: { issue_id: "a", id: "c9" } }),
    exchange("quiet", "a1", "pm", "no_response", 60, { basis: "inferred" }),
    exchange("done", "b", "pm", "answered", 50),
    exchange("ask", "pm", "me", "waiting_member", 40),
  ],
  runs: [{ id: "r1", issue_id: "a", status: "completed", start: ago(200), end: ago(150) }],
  waits: [],
  ...extra,
});
