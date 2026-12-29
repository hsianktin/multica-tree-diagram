import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import type { UseCommentTriggerPreviewResult } from "../hooks/use-comment-trigger-preview";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { RESOURCES } from "../../test/i18n";
import { I18nProvider } from "@multica/core/i18n/react";
import { CommentInput } from "./comment-input";
import { ReplyInput } from "./reply-input";

const preview = vi.hoisted(() => ({ current: {} as unknown }));
vi.mock("../hooks/use-comment-trigger-preview", () => ({
  useCommentTriggerPreview: () => preview.current as UseCommentTriggerPreviewResult,
}));
vi.mock("../hooks/use-quick-action-menu", () => ({ useQuickActionMenu: () => undefined }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("./comment-trigger-chips", () => ({
  CommentTriggerChips: ({ onToggle }: { onToggle: (id: string) => void }) => (
    <button type="button" onClick={() => onToggle("walt")}>toggle Walt</button>
  ),
}));
vi.mock("./comment-editor", async () => {
  const { useImperativeHandle } = await import("react");
  return {
    CommentEditor: ({ ref, onSubmit, onReady }: { ref: React.Ref<unknown>; onSubmit: () => void; onReady?: () => void }) => {
      useImperativeHandle(ref, () => ({
        getMarkdown: () => "hello", clearContent() {}, focus() {}, blur() {}, hasActiveUploads: () => false,
      }));
      return <button type="button" onClick={() => { onReady?.(); onSubmit(); }}>send now</button>;
    },
  };
});

const walt = { id: "walt", name: "Walt", source: "issue_assignee", reason: "" };
const state = (status: string, agents: unknown[]) => ({ status, agents, blocked: [] });

beforeEach(() => useCommentDraftStore.setState({
  drafts: { "new:i": { content: "hello" }, "reply:i:c": { content: "hello" } } as never,
}));

function mount(ui: () => ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const tree = () => (
    <I18nProvider locale="en" resources={RESOURCES}>
      <QueryClientProvider client={client}>{ui()}</QueryClientProvider>
    </I18nProvider>
  );
  const view = render(tree());
  return (next: unknown) => { preview.current = next; view.rerender(tree()); };
}

// A skipped Agent must not start because a recheck was slow or failed.
it.each(["comment", "reply"])("keeps a skip choice through an unconfirmed %s preview", async (kind) => {
  const onSubmit = vi.fn().mockResolvedValue(false);
  preview.current = state("ready", [walt]);
  const update = mount(() => kind === "comment"
    ? <CommentInput issueId="i" onSubmit={onSubmit} />
    : <ReplyInput issueId="i" parentId="c" avatarType="member" avatarId="u" draftKey="reply:i:c" onSubmit={onSubmit} />);
  fireEvent.click(screen.getByText("toggle Walt"));

  for (const [status, agents] of [["loading", [walt]], ["loading", []], ["error", []]] as const) {
    onSubmit.mockClear();
    update(state(status, [...agents]));
    fireEvent.click(screen.getByText("send now"));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("hello", undefined, ["walt"]));
    await waitFor(() => expect(document.querySelector("[aria-busy=true]")).toBeNull());
  }

  // A confirmed answer without Walt ends the choice.
  onSubmit.mockClear();
  update(state("ready", []));
  fireEvent.click(screen.getByText("send now"));
  await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("hello", undefined, undefined));
});
