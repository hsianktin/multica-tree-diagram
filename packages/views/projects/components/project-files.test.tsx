import { Blob } from "node:buffer";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createQueryClient } from "@multica/core/query-client";
import { projectKeys } from "@multica/core/projects/queries";
import { renderWithI18n } from "../../test/i18n";
import { ProjectFiles } from "./project-files";

const api = vi.hoisted(() => ({
  listProjectFiles: vi.fn(),
  getProjectFile: vi.fn(),
  saveProjectFile: vi.fn(),
  attachProjectFile: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({ api, ApiError: class extends Error {}, PreviewTooLargeError: class extends Error {} }));
vi.mock("./project-resources-section", () => ({ ProjectResourcesSection: () => null }));
vi.mock("../../issues/components/comment-card", () => ({ AttachmentList: () => null }));
vi.mock("../../rich-content", () => ({ RichContent: () => null }));

const list = (modified = "2026-01-01") => ({
  mounted: true,
  entries: ["a.png", "b.png", "c.pdf", "d.pdf", "a.txt", "b.txt"].map((name) => ({
    name, modified, size: 5, directory: false, editable: name.endsWith(".txt"),
  })),
  attachments: [],
});

const create = vi.fn();
const revoke = vi.fn();
beforeEach(() => {
  vi.resetAllMocks();
  api.listProjectFiles.mockResolvedValue(list());
  api.getProjectFile.mockImplementation(async (_id, name) => new Blob([name]));
  create.mockImplementation(() => "blob:" + create.mock.calls.length);
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = create;
    static revokeObjectURL = revoke;
  });
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function mount() {
  const client = createQueryClient();
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retry: false } });
  const pane = (wsId: string, projectId: string) => (
    <QueryClientProvider client={client}>
      <ProjectFiles wsId={wsId} projectId={projectId} />
    </QueryClientProvider>
  );
  const view = renderWithI18n(pane("ws", "p"));
  await screen.findByTitle("a.png");
  return { ...view, client, pane };
}

const pdf = (name: string) => waitFor(() => {
  const frame = document.querySelector(`iframe[title="${name}"]`);
  expect(frame).toBeInTheDocument();
  return frame;
});
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const select = (name: string) => fireEvent.click(screen.getByText(name, { selector: "span" }));

it("reuses just the previous completed preview and releases every object URL", async () => {
  const { client, unmount } = await mount();
  const decode = vi.spyOn(TextDecoder.prototype, "decode");
  for (const name of ["a.png", "b.png", "a.png", "c.pdf", "d.pdf", "c.pdf", "a.txt", "b.txt", "a.txt"]) {
    select(name);
    if (name.endsWith(".png")) await screen.findByAltText(name);
    else if (name.endsWith(".pdf")) await pdf(name);
    else await screen.findByText(name, { selector: "pre" });
  }
  const reads = api.getProjectFile.mock.calls.map(([, name]) => name);
  const decodes = decode.mock.calls.length;
  expect(create).toHaveBeenCalledTimes(6);
  expect(reads).toEqual(["a.png", "b.png", "c.pdf", "d.pdf", "a.txt", "b.txt"]);
  expect(decodes).toBe(2);
  expect(revoke.mock.calls.flat()).toEqual(create.mock.results.map((r) => r.value));
  const retained = () => client.getQueryCache().getAll().filter((q) => q.queryKey.length > 5 && q.state.data !== undefined);
  await waitFor(() => expect(retained()).toHaveLength(2));
  unmount();
  await waitFor(() => expect(retained()).toHaveLength(0));
});

it("aborts A, shows B and skips decoding even when A finishes last", async () => {
  await mount();
  const a = Promise.withResolvers<Blob>();
  api.getProjectFile.mockReturnValueOnce(a.promise);
  select("a.txt");
  const signal = api.getProjectFile.mock.calls[0]![2] as AbortSignal;
  select("b.txt");
  await screen.findByText("b.txt", { selector: "pre" });
  expect(signal.aborted).toBe(true);
  const decode = vi.spyOn(TextDecoder.prototype, "decode");
  await act(async () => a.resolve(new Blob(["too late"])));
  expect(decode).not.toHaveBeenCalled();
  expect(screen.getByText("b.txt", { selector: "pre" })).toBeVisible();
});

it("never assigns a previous URL to a different image, even for a single commit", async () => {
  await mount();
  select("a.png");
  const first = await screen.findByAltText("a.png");
  const src = first.getAttribute("src");
  const assigned = vi.spyOn(Element.prototype, "setAttribute");
  select("b.png");
  await screen.findByAltText("b.png");
  expect(assigned).not.toHaveBeenCalledWith("src", src);
  expect(first).not.toBeInTheDocument();
});

it("refreshes a replacement even when the path, size and timestamp are unchanged", async () => {
  await mount();
  select("c.pdf");
  const first = await pdf("c.pdf");
  api.getProjectFile.mockResolvedValueOnce(new Blob(["rev 2"]));
  click("Refresh files");
  await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
  expect(first).not.toBeInTheDocument();
  expect(api.getProjectFile).toHaveBeenCalledTimes(2);
  expect(await create.mock.calls[1]![0].text()).toBe("rev 2");
  expect(revoke).toHaveBeenCalledWith("blob:1");
  expect(await pdf("c.pdf")).toHaveAttribute("src", "blob:2");
});

it("drops the preview if a directory refresh fails", async () => {
  const { client } = await mount();
  select("a.png");
  await screen.findByAltText("a.png");
  api.listProjectFiles.mockRejectedValueOnce(new Error("denied"));
  await act(() => client.invalidateQueries({ queryKey: projectKeys.files("ws", "p", "") }));
  await screen.findByRole("alert");
  expect(screen.queryByAltText("a.png")).toBeNull();
  expect(revoke).toHaveBeenCalledWith("blob:1");
});

it("rechecks expired previews before displaying them and clears retained data on denial", async () => {
  await mount();
  select("a.png");
  await screen.findByAltText("a.png");
  select("b.png");
  await screen.findByAltText("b.png");
  const clock = vi.spyOn(Date, "now").mockReturnValue(Date.now() + 31_000);
  const pending = Promise.withResolvers<Blob>();
  api.getProjectFile.mockReturnValueOnce(pending.promise);
  select("a.png");
  expect(screen.queryByRole("img")).toBeNull();
  await act(async () => pending.reject(new Error("denied")));
  await screen.findByRole("alert");
  expect(screen.queryByRole("img")).toBeNull();
  clock.mockRestore();
  select("b.png");
  await screen.findByAltText("b.png");
  expect(api.getProjectFile).toHaveBeenCalledTimes(4);
});

it("does not carry a draft, selection or retained bytes across projects or workspaces", async () => {
  const { rerender, pane } = await mount();
  select("a.png");
  await screen.findByAltText("a.png");
  select("a.txt");
  await screen.findByText("a.txt", { selector: "pre" });
  click("Edit");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "private" } });
  rerender(pane("ws", "other"));
  await screen.findByTitle("a.png");
  expect(screen.queryByDisplayValue("private")).toBeNull();
  select("a.png");
  await screen.findByAltText("a.png");
  rerender(pane("ws2", "other"));
  await screen.findByTitle("a.png");
  expect(screen.queryByRole("img")).toBeNull();
  expect(revoke).toHaveBeenCalledTimes(2);
  select("a.png");
  await screen.findByAltText("a.png");
  expect(api.getProjectFile.mock.calls.map(([id]) => id)).toEqual(["p", "p", "other", "other"]);
});

it("keeps a dirty draft and its original base through a revision change, then links the live path", async () => {
  const { client } = await mount();
  select("a.txt");
  await screen.findByText("a.txt", { selector: "pre" });
  click("Edit");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "draft" } });
  api.getProjectFile.mockResolvedValueOnce(new Blob(["newer"]));
  api.listProjectFiles.mockResolvedValue(list("2026-01-02"));
  await act(() => client.invalidateQueries({ queryKey: projectKeys.files("ws", "p", "") }));
  await waitFor(() => expect(api.getProjectFile).toHaveBeenCalledTimes(2));
  click("Preview");
  expect(screen.getByText("draft", { selector: "pre" })).toBeVisible();
  click("Edit");
  expect(screen.getByRole("textbox")).toHaveValue("draft");
  api.getProjectFile.mockResolvedValueOnce(new Blob(["draft"]));
  click("Save");
  await screen.findByText("draft", { selector: "pre" });
  expect(api.saveProjectFile).toHaveBeenCalledWith("p", "a.txt", "a.txt", "draft");
  click("Attach to issue");
  fireEvent.change(screen.getByLabelText("Issue ID"), { target: { value: "ISS-42" } });
  click("Link original");
  await waitFor(() => expect(api.attachProjectFile).toHaveBeenCalledWith("p", "a.txt", "ISS-42"));
});

it("returns to the completed PDF while the next image is pending and ignores its late bytes", async () => {
  const { unmount } = await mount();
  select("c.pdf");
  await pdf("c.pdf");
  const pending = Promise.withResolvers<Blob>();
  api.getProjectFile.mockReturnValueOnce(pending.promise);
  select("a.png");
  expect(revoke).toHaveBeenCalledWith("blob:1");
  select("c.pdf");
  expect(api.getProjectFile.mock.calls[1]![2].aborted).toBe(true);
  await act(async () => pending.resolve(new Blob(["late"])));
  expect(await pdf("c.pdf")).toHaveAttribute("src", "blob:2");
  expect(api.getProjectFile).toHaveBeenCalledTimes(2);
  expect(create).toHaveBeenCalledTimes(2);
  unmount();
  expect(revoke).toHaveBeenCalledWith("blob:2");
});

it("allows retry after a failed directory read without exposing or losing a dirty draft", async () => {
  const { client, container } = await mount();
  select("a.txt");
  await screen.findByText("a.txt", { selector: "pre" });
  click("Edit");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "draft" } });
  api.listProjectFiles.mockRejectedValueOnce(new Error("denied"));
  await act(() => client.invalidateQueries({ queryKey: projectKeys.files("ws", "p", "") }));
  await screen.findByRole("alert");
  expect(screen.queryByDisplayValue("draft")).toBeNull();
  fireEvent.click(screen.getByText("Refresh files"));
  await screen.findByDisplayValue("draft");
  expect(container.querySelector("aside")).toHaveAttribute("inert");
});
