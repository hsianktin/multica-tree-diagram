import { Blob } from "node:buffer";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createQueryClient } from "@multica/core/query-client";
import { useFileDock } from "./file-dock";
import { conversationFilePinsOptions, projectKeys } from "@multica/core/projects/queries";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";

const api = vi.hoisted(() => ({ listConversationFilePins: vi.fn(), changeConversationFilePin: vi.fn(), getConversationPinAttachment: vi.fn(), listProjectFiles: vi.fn(), getProjectFile: vi.fn() }));
vi.mock("@multica/core/api", () => ({ api }));
vi.mock("../../rich-content", () => ({ RichContent: ({ content }: { content: string }) => <p>{content}</p> }));

const copyText = vi.hoisted(() => vi.fn(async (_text: string) => true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText }));

const scope = { wsId: "ws", projectId: "paper", conversationId: "issue-a" };
const issueA = { kind: "issue" as const, id: "issue-a" };
function Harness({ target = scope }) {
  const dock = useFileDock(target.wsId, { kind: "issue", id: target.conversationId }, target.projectId);
  return (
    <>
      {dock.trigger}
      {["a.pdf", "b.png", "c.md"].map((file) => (
        <button key={file} onClick={() => dock.change({ label: "fig/" + file, path: "fig/" + file })}>{file}</button>
      ))}
      {dock.dock}
    </>
  );
}
const pane = (target = scope) => (
  <QueryClientProvider client={createQueryClient()}>
    <Harness target={target} />
  </QueryClientProvider>
);
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const listing = (modified: string) => ({
  mounted: true,
  entries: ["a.pdf", "b.png", "c.md"].map((name) => ({ name, modified, size: 8, directory: false })),
});
const revoke = vi.fn();
beforeEach(() => {
  vi.resetAllMocks();
  let pins: { label: string; path: string }[] = [];
  api.listConversationFilePins.mockImplementation(async (target) => target.id === "issue-a" ? pins : []);
  api.changeConversationFilePin.mockImplementation(async (_, input) => {
    pins = pins.filter((p) => p.label !== input.label);
    if (!input.remove) pins = [input, ...pins];
  });
  api.listProjectFiles.mockResolvedValue(listing("2026-01-01"));
  api.getProjectFile.mockImplementation(async (_id, path) => new Blob([path]));
  let id = 0;
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = () => "blob:" + ++id;
    static revokeObjectURL = revoke;
  });
});
afterEach(() => {
  vi.unstubAllGlobals();
});

it("shares server pins between clients and removes them by label", async () => {
  const view = renderWithI18n(pane());
  click("a.pdf");
  await screen.findByTitle("a.pdf");
  click("b.png");
  await screen.findByAltText("b.png");
  view.unmount();
  const other = renderWithI18n(pane({ ...scope, conversationId: "issue-b" }));
  click("Pinned files");
  await screen.findByText(/Ask your agent/);
  other.unmount();
  renderWithI18n(pane());
  click("Pinned files");
  await screen.findByAltText("b.png");
  click("Unpin from sidebar");
  await screen.findByTitle("a.pdf");
  expect(api.changeConversationFilePin).toHaveBeenCalledWith(issueA, { label: "fig/b.png", remove: true });
  expect(screen.queryByAltText("b.png")).toBeNull();
});

it("replaces an attachment without reading the mounted folder or duplicating a tab", async () => {
  const client = createQueryClient();
  const pin = (id: string) => ({ label: "Draft", attachment_id: id, filename: "draft.pdf", path: "", size: 5 });
  api.listConversationFilePins.mockResolvedValue([pin("first")]);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob([id]));
  renderWithI18n(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  click("Pinned files");
  await screen.findByTitle("draft.pdf");
  act(() => { client.setQueryData(conversationFilePinsOptions("ws", issueA, "paper").queryKey, [pin("next")]); });
  await waitFor(() => expect(screen.getByTitle("draft.pdf")).toHaveAttribute("src", "blob:2#navpanes=0&view=FitH"));
  expect(screen.getAllByRole("button", { name: "Draft" })).toHaveLength(1);
  expect(api.listProjectFiles).not.toHaveBeenCalled();
  expect(revoke).toHaveBeenCalledWith("blob:1");
  fireEvent.keyDown(screen.getByRole("complementary"), { key: "Escape" });
  expect(screen.getByRole("button", { name: "Pinned files" })).toHaveFocus();
});

it("checks metadata on focus and forces a new read on refresh even for identical metadata", async () => {
  renderWithI18n(pane());
  click("a.pdf");
  const frame = await screen.findByTitle("a.pdf");
  fireEvent.focus(window);
  await waitFor(() => expect(api.listProjectFiles).toHaveBeenCalledTimes(2));
  expect(api.listProjectFiles).toHaveBeenCalledWith("paper", "fig");
  expect(api.getProjectFile).toHaveBeenCalledTimes(1);
  const pending = Promise.withResolvers<Blob>();
  api.getProjectFile.mockReturnValueOnce(pending.promise);
  click("Refresh files");
  expect(frame).not.toBeInTheDocument();
  expect(revoke).toHaveBeenCalledWith("blob:1");
  await waitFor(() => expect(api.getProjectFile).toHaveBeenCalledTimes(2));
  await act(() => pending.resolve(new Blob(["changed"])));
  expect(await screen.findByTitle("a.pdf")).toHaveAttribute("src", "blob:2#navpanes=0&view=FitH");
  api.listProjectFiles.mockResolvedValue(listing("2026-01-02"));
  fireEvent.focus(window);
  await waitFor(() => expect(screen.getByTitle("a.pdf")).toHaveAttribute("src", "blob:3#navpanes=0&view=FitH"));
});

it("keeps an unchanged file open through project events and background checks", async () => {
  const client = createQueryClient();
  const pin = (id: string) => ({ label: "Paper", attachment_id: id, filename: "paper.pdf", path: "", size: 5 });
  api.listConversationFilePins.mockResolvedValue([pin("first"), { label: "a.pdf", path: "fig/a.pdf" }]);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob([id]));
  renderWithI18n(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  click("Pinned files");
  const projectEvent = () => act(() => client.invalidateQueries({ queryKey: projectKeys.all("ws") }));

  const attached = await screen.findByTitle("paper.pdf");
  await projectEvent();
  expect(api.getConversationPinAttachment).toHaveBeenCalledTimes(1);
  expect(screen.getByTitle("paper.pdf")).toBe(attached);

  fireEvent.click(screen.getAllByRole("button", { name: "a.pdf" }).at(-1)!);
  const mounted = await screen.findByTitle("a.pdf");
  const checks = api.listProjectFiles.mock.calls.length;
  const pending = Promise.withResolvers<ReturnType<typeof listing>>();
  api.listProjectFiles.mockReturnValueOnce(pending.promise);
  fireEvent.focus(window);
  await waitFor(() => expect(api.listProjectFiles).toHaveBeenCalledTimes(checks + 1));
  expect(screen.getByRole("button", { name: "Refresh files" })).toBeEnabled();
  await act(() => pending.resolve(listing("2026-01-01")));
  await projectEvent();
  expect(api.getProjectFile).toHaveBeenCalledTimes(1);
  expect(screen.getByTitle("a.pdf")).toBe(mounted);

  api.listProjectFiles.mockResolvedValue(listing("2026-01-02"));
  await projectEvent();
  await waitFor(() => expect(api.getProjectFile).toHaveBeenCalledTimes(2));
});

it("drops removed content, explains unmounting", async () => {
  renderWithI18n(pane());
  click("c.md");
  await screen.findByText("fig/c.md", { selector: "p" });
  api.listProjectFiles.mockResolvedValue({ mounted: true, entries: [] });
  click("Refresh files");
  expect(await screen.findByRole("alert")).toHaveTextContent("File missing");
  expect(screen.queryByText("fig/c.md", { selector: "p" })).toBeNull();
  api.listProjectFiles.mockResolvedValue({ mounted: false, entries: [] });
  click("Refresh files");
  await screen.findByText(/Settings → Features/);
});

it("keeps the selected tab, scroll and focus when an agent publishes multiple revisions", async () => {
  const client = createQueryClient();
  const pin = (label: string, id: string) => ({ label, attachment_id: id, filename: label, path: "", size: 8 });
  const update = (...pins: ReturnType<typeof pin>[]) => act(() => {
    client.setQueryData(conversationFilePinsOptions("ws", issueA, "paper").queryKey, pins);
  });
  const notes = pin("notes.md", "first");
  const chart = pin("chart.html", "chart1");
  api.listConversationFilePins.mockResolvedValue([notes]);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob(["<b>" + id + "</b>"]));
  renderWithI18n(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  click("Pinned files");
  await screen.findByText("<b>first</b>");
  const region = screen.getByRole("region");
  fireEvent.scroll(region, { target: { scrollTop: 160 } });
  const active = screen.getByRole("button", { name: "notes.md" });
  active.focus();
  update(chart, notes);
  await screen.findByTitle("Updated");
  expect(active).toHaveFocus();
  expect(active).toHaveAttribute("aria-pressed", "true");
  expect(api.getConversationPinAttachment).toHaveBeenCalledTimes(1);
  fireEvent.keyDown(active, { key: "Home" });
  expect(screen.getByRole("button", { name: "chart.html" })).toHaveFocus();
  click("chart.html");
  const frame = await screen.findByTitle("chart.html");
  expect(frame).toHaveAttribute("sandbox", "allow-scripts");
  expect(frame.getAttribute("srcdoc")).toContain("default-src 'none'");
  expect(frame.getAttribute("srcdoc")).toContain("chart1");
  expect(screen.queryByTitle("Updated")).toBeNull();
  update(pin("chart.html", "chart2"), pin("notes.md", "second"));
  await waitFor(() => expect(screen.getByTitle("chart.html").getAttribute("srcdoc")).toContain("chart2"));
  expect(screen.getByRole("status")).toHaveTextContent("Updated");
  click("Show source");
  expect(screen.getByText("<b>chart2</b>")).toBeInTheDocument();
  click("Show preview");
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "notes.md" } });
  await screen.findByText("<b>second</b>");
  expect(screen.getByRole("region").scrollTop).toBe(160);
  expect(api.listProjectFiles).not.toHaveBeenCalled();
});

it("renders a static HTML preview in the desktop renderer", async () => {
  vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
  api.listConversationFilePins.mockResolvedValue([{ label: "Report", path: "", filename: "demo.html", attachment_id: "demo", size: 100 }]);
  api.getConversationPinAttachment.mockResolvedValue(new Blob(["<script>alert('example')</script>"]));
  renderWithI18n(pane());
  click("Pinned files");
  const frame = await screen.findByTitle("demo.html");
  expect(frame).toHaveAttribute("sandbox", "");
  expect(frame.getAttribute("srcdoc")).not.toContain("script-src");
});

it("isolates a pending same-project conversation switch and never reuses the old attachment", async () => {
  const client = createQueryClient();
  const report = (id: string) => ({ label: "Report", attachment_id: id, filename: "report.md", path: "", size: 10 });
  const pending = Promise.withResolvers<ReturnType<typeof report>[]>();
  api.listConversationFilePins.mockImplementation(async target => target.id === "issue-a" ? [report("first")] : pending.promise);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob([id]));
  const view = renderWithI18n(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  click("Pinned files");
  await screen.findByText("first");
  const other = { ...scope, conversationId: "issue-b" };
  view.rerender(<QueryClientProvider client={client}><Harness target={other} /></QueryClientProvider>);
  expect(screen.queryByText("first")).toBeNull();
  click("Pinned files");
  expect(screen.queryByText("first")).toBeNull();
  await act(() => pending.resolve([report("second")]));
  await screen.findByText("second");
  expect(api.getConversationPinAttachment).toHaveBeenLastCalledWith(
    { kind: "issue", id: "issue-b" }, "second", expect.any(AbortSignal),
  );
});

it("opens a linked label, lists alternatives on a miss, and copies canonical file and list links", async () => {
  const client = createQueryClient();
  const report = (label: string, id: string) => ({ label, attachment_id: id, filename: "report.md", path: "", size: 10 });
  api.listConversationFilePins.mockResolvedValue([report("other", "first"), report("图 / A+B", "second")]);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob([id]));
  const replace = vi.fn();
  function page(query: string) {
    const nav: NavigationAdapter = {
      pathname: "/workspace/issues/issue-a", searchParams: new URLSearchParams(query), hash: "",
      push: vi.fn(), replace, back: vi.fn(), getShareableUrl: href => "https://app.example" + href,
    };
    return <WorkspaceSlugProvider slug="workspace"><NavigationProvider value={nav}>
      <QueryClientProvider client={client}><Harness target={{ ...scope, projectId: "" }} /></QueryClientProvider>
    </NavigationProvider></WorkspaceSlugProvider>;
  }
  const query = "pins=1&pin=" + encodeURIComponent("图 / A+B");
  const view = renderWithI18n(page(query));
  await screen.findByText("second");
  click("Copy selected file link");
  expect(copyText).toHaveBeenCalledWith("https://app.example/workspace/issues/issue-a?pins=1&pin=%E5%9B%BE+%2F+A%2BB");
  click("Copy all pins link");
  expect(copyText).toHaveBeenLastCalledWith("https://app.example/workspace/issues/issue-a?pins=1");
  expect(api.listProjectFiles).not.toHaveBeenCalled();
  // The adapter has not yet committed the replace() that clears the old query.
  click("Close pinned files");
  expect(screen.queryByRole("complementary")).toBeNull();
  act(() => {
    window.dispatchEvent(new CustomEvent("multica:navigate", {
      detail: { path: "/workspace/issues/issue-b?" + query, disposition: "push" },
    }));
  });
  expect(screen.getByRole("button", { name: "Pinned files" })).toHaveAttribute("aria-expanded", "false");
  act(() => {
    window.dispatchEvent(new CustomEvent("multica:navigate", {
      detail: { path: "/workspace/issues/issue-a?" + query, disposition: "push" },
    }));
  });
  expect(screen.getByRole("button", { name: "Pinned files" })).toHaveAttribute("aria-expanded", "true");
  await screen.findByRole("complementary");
  await screen.findByText("second");
  view.rerender(page("pins=1&pin=missing"));
  expect(screen.queryByText("second")).toBeNull();
  await screen.findByText(/This pin is unavailable/);
  click("other");
  await screen.findByText("first");
  expect(replace).toHaveBeenCalledWith("/workspace/issues/issue-a");
  view.rerender(page(""));
  click("Close pinned files");
  view.rerender(page(query));
  await screen.findByText("second");
});


it("revalidates the path pins before reading files in a conversation's new project", async () => {
  const client = createQueryClient();
  const pending = Promise.withResolvers<[]>();
  api.listConversationFilePins.mockResolvedValueOnce([{ label: "Notes", path: "fig/c.md" }])
    .mockReturnValueOnce(pending.promise);
  const view = renderWithI18n(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  click("Pinned files");
  await screen.findByText("fig/c.md", { selector: "p" });
  view.rerender(<QueryClientProvider client={client}><Harness target={{ ...scope, projectId: "other-project" }} /></QueryClientProvider>);
  expect(screen.queryByText("fig/c.md", { selector: "p" })).toBeNull();
  await act(() => pending.resolve([]));
  await screen.findByText(/Files your agent pins appear here/);
  expect(api.getProjectFile).not.toHaveBeenCalledWith("other-project", "fig/c.md", expect.anything());
});


it("captures the live reader position before refresh even before a scroll event is delivered", async () => {
  renderWithI18n(pane());
  click("c.md");
  await screen.findByText("fig/c.md", { selector: "p" });
  const region = screen.getByRole("region");
  region.scrollTop = 300;
  api.getProjectFile.mockResolvedValue(new Blob(["revised"]));
  click("Refresh files");
  await screen.findByText("revised");
  expect(region.scrollTop).toBe(300);
});

it("reopens an unchanged attachment without loading it again", async () => {
  api.listConversationFilePins.mockResolvedValue([{ label: "Draft", attachment_id: "first", filename: "draft.pdf", path: "", size: 5 }]);
  api.getConversationPinAttachment.mockImplementation(async (_, id) => new Blob([id]));
  renderWithI18n(pane());
  click("Pinned files");
  await screen.findByTitle("draft.pdf");
  fireEvent.keyDown(screen.getByRole("complementary"), { key: "Escape" });
  await waitFor(() => expect(screen.queryByTitle("draft.pdf")).toBeNull());
  click("Pinned files");
  await screen.findByTitle("draft.pdf");
  expect(api.getConversationPinAttachment).toHaveBeenCalledTimes(1);
});
