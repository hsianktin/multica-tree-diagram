// @vitest-environment jsdom

import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { FloatingChat } from "./floating-chat";

const state = vi.hoisted(() => ({
  floatingChatEnabled: true,
  hydratedWorkspaceSlug: "acme",
  pathname: "/acme/issues",
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (value: typeof state) => unknown) => selector(state),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
  }),
}));
vi.mock("../navigation", () => ({
  useNavigation: () => ({ pathname: state.pathname }),
}));
vi.mock("./components/chat-window", () => ({
  ChatWindow: () => <div data-testid="multica-chat-window" />,
}));
vi.mock("./components/chat-fab", () => ({
  ChatFab: () => <button>Ask Multica</button>,
}));

describe("FloatingChat", () => {
  beforeEach(() => {
    state.floatingChatEnabled = true;
    state.pathname = "/acme/issues";
  });

  it("keeps a single launcher and window outside the Chat tab", () => {
    render(<FloatingChat />);
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.getByTestId("multica-chat-window")).toBeInTheDocument();
  });

  it("hides the overlay on the Chat tab or when disabled", () => {
    state.pathname = "/acme/chat";
    const view = render(<FloatingChat />);
    expect(view.container).toBeEmptyDOMElement();
    state.pathname = "/acme/issues";
    state.floatingChatEnabled = false;
    view.rerender(<FloatingChat />);
    expect(view.container).toBeEmptyDOMElement();
  });
});
