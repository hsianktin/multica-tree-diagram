// @vitest-environment jsdom

import { cloneElement, type ReactElement, type ReactNode } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ChatFab } from "./chat-fab";

const toggle = vi.fn();

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: [] }),
}));
vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (state: { isOpen: boolean; toggle: () => void }) => unknown) =>
    selector({ isOpen: false, toggle }),
}));
vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({}),
  countUnreadChatSessions: () => 0,
  hasPendingChatTasksOptions: () => ({}),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/logger", () => ({
  createLogger: () => ({ info: vi.fn() }),
}));
vi.mock("@multica/core/shortcuts", () => ({ useShortcut: () => null }));
vi.mock("../../common/shortcut-keycaps", () => ({ ShortcutKeycaps: () => null }));
vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (select: (bundle: { fab: { default: string; running: string; unread: string } }) => string) =>
      select({ fab: { default: "Ask Multica", running: "Working", unread: "Unread" } }),
  }),
}));
vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: ReactNode }) => <>{children}</>,
  TooltipContent: ({ children }: { children: ReactNode }) => <>{children}</>,
  TooltipTrigger: ({
    children,
    render: trigger,
    ...props
  }: {
    children: ReactNode;
    render?: ReactElement;
    [key: string]: unknown;
  }) => trigger ? cloneElement(trigger, props, children) : <button type="button" {...props}>{children}</button>,
}));

describe("ChatFab", () => {
  it("opens Multica Chat from the only floating launcher", () => {
    render(<ChatFab />);
    const chat = screen.getByRole("button");
    expect(chat).toHaveAccessibleName("Ask Multica");
    expect(chat.className).toContain("size-[var(--chat-launcher-size)]");
    fireEvent.click(chat);
    expect(toggle).toHaveBeenCalledTimes(1);
  });
});
