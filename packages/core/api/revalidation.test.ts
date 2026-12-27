// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const row = {
  id: "item-1", workspace_id: "ws-1", recipient_type: "member", recipient_id: "u-1", actor_type: null, actor_id: null,
  type: "mentioned", severity: "info", issue_id: null, title: "One", body: null, issue_status: null,
  read: false, archived: false, created_at: "2026-01-01T00:00:00Z", details: null,
};
const fetchMock = vi.fn<typeof fetch>();

function answer(status: number, body: unknown, etag?: string) {
  fetchMock.mockResolvedValueOnce(new Response(status === 304 ? null : JSON.stringify(body), {
    status, headers: etag ? { ETag: etag } : {},
  }));
}
const sentTag = (call: number) =>
  (fetchMock.mock.calls[call]![1]!.headers as Record<string, string>)["If-None-Match"];

describe("revalidated reads", () => {
  beforeEach(() => { fetchMock.mockReset(); vi.stubGlobal("fetch", fetchMock); });
  afterEach(() => vi.unstubAllGlobals());

  it("returns the held object on 304 and the new body once it changes", async () => {
    const api = new ApiClient("");
    answer(200, [row], 'W/"a"');
    answer(304, null, 'W/"a"');
    answer(200, [{ ...row, title: "Two" }], 'W/"b"');
    const first = await api.listInbox();
    expect(await api.listInbox()).toBe(first);
    expect((await api.listInbox())[0]?.title).toBe("Two");
    expect([sentTag(0), sentTag(1), sentTag(2)]).toEqual([undefined, 'W/"a"', 'W/"a"']);
  });

  it("sends no condition to a server without ETags", async () => {
    const api = new ApiClient("");
    answer(200, [row]);
    answer(200, [row]);
    await api.listInbox();
    await api.listInbox();
    expect(sentTag(1)).toBeUndefined();
  });

  it("forgets held responses on sign-out, including one still in flight", async () => {
    const api = new ApiClient("");
    answer(200, [row], 'W/"a"');
    await api.listInbox();
    api.setToken(null);
    answer(200, [row], 'W/"a"');
    const inFlight = api.listInbox();
    expect(sentTag(1)).toBeUndefined();
    api.setToken(null);
    await inFlight;
    answer(200, [row], 'W/"a"');
    await api.listInbox();
    expect(sentTag(2)).toBeUndefined();
  });

  it("degrades a malformed body to an empty list", async () => {
    const api = new ApiClient("");
    answer(200, { nope: true }, 'W/"a"');
    expect(await api.listInbox()).toEqual([]);
  });
});
