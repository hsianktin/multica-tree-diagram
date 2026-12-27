// @vitest-environment node
import { expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import { api, PreviewTooLargeError } from "../api";
import { projectFileMediaOptions, projectFileTextOptions } from "./queries";

vi.mock("../api", async (importOriginal) => ({
  ...await importOriginal<typeof import("../api")>(),
  api: { getProjectFile: vi.fn() },
}));

it("rejects files that grew beyond preview limits before decoding or caching them", async () => {
  const client = new QueryClient();
  const text = projectFileTextOptions("ws", "p", "notes.txt", "today");
  const media = projectFileMediaOptions("ws", "p", "paper.pdf", "today");
  const oversized = new Blob();
  const read = vi.spyOn(oversized, "arrayBuffer");
  vi.mocked(api.getProjectFile).mockResolvedValue(oversized);

  Object.defineProperty(oversized, "size", { value: 1024 * 1024 + 1, configurable: true });
  await expect(client.fetchQuery(text)).rejects.toBeInstanceOf(PreviewTooLargeError);
  expect(read).not.toHaveBeenCalled();
  Object.defineProperty(oversized, "size", { value: 25 * 1024 * 1024 + 1 });
  await expect(client.fetchQuery(media)).rejects.toBeInstanceOf(PreviewTooLargeError);
  expect(client.getQueryData(media.queryKey)).toBeUndefined();
  client.clear();
});
