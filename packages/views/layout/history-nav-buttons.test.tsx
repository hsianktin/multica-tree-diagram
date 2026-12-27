import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { HistoryNavButtons } from "./history-nav-buttons";

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    forward: vi.fn(),
    pathname: "/w/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
}

function renderWithAdapter(adapter: NavigationAdapter) {
  return renderWithI18n(
    <NavigationProvider value={adapter}>
      <HistoryNavButtons />
    </NavigationProvider>,
  );
}

describe("HistoryNavButtons (adapter-driven, web)", () => {
  it("enables back and forward when the adapter reports in-app history", () => {
    const adapter = makeAdapter({
      canGoBack: () => true,
      canGoForward: () => true,
    });
    renderWithAdapter(adapter);

    const back = screen.getByRole("button", { name: "Go back" });
    const forward = screen.getByRole("button", { name: "Go forward" });
    expect(back).toBeEnabled();
    expect(forward).toBeEnabled();

    fireEvent.click(back);
    expect(adapter.back).toHaveBeenCalledTimes(1);
    fireEvent.click(forward);
    expect(adapter.forward).toHaveBeenCalledTimes(1);
  });

  it("is disabled after a cold open, so it can never step off the app", () => {
    const adapter = makeAdapter({
      canGoBack: () => false,
      canGoForward: () => false,
    });
    renderWithAdapter(adapter);

    const back = screen.getByRole("button", { name: "Go back" });
    expect(back).toBeDisabled();
    expect(screen.getByRole("button", { name: "Go forward" })).toBeDisabled();
    fireEvent.click(back);
    expect(adapter.back).not.toHaveBeenCalled();
  });

  it("treats an adapter that cannot answer as having no history", () => {
    // No canGoBack / canGoForward: a browser without the Navigation API.
    renderWithAdapter(makeAdapter());

    expect(screen.getByRole("button", { name: "Go back" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Go forward" })).toBeDisabled();
  });

  it("renders nothing outside a navigation provider", () => {
    const { container } = renderWithI18n(<HistoryNavButtons />);
    expect(container.querySelector("[data-slot='history-nav']")).toBeNull();
  });

  it("names the control in every locale", () => {
    renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <HistoryNavButtons />
      </NavigationProvider>,
      { locale: "zh-Hans" },
    );
    expect(screen.getByRole("button", { name: "后退" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "前进" })).toBeInTheDocument();
  });
});

describe("HistoryNavButtons (explicit history, desktop tab)", () => {
  it("follows the supplied tab history instead of the adapter", () => {
    const goBack = vi.fn();
    const goForward = vi.fn();
    const adapter = makeAdapter({ canGoBack: () => false });
    renderWithI18n(
      <NavigationProvider value={adapter}>
        <HistoryNavButtons
          history={{ canGoBack: true, canGoForward: false, goBack, goForward }}
        />
      </NavigationProvider>,
    );

    const back = screen.getByRole("button", { name: "Go back" });
    expect(back).toBeEnabled();
    expect(screen.getByRole("button", { name: "Go forward" })).toBeDisabled();

    fireEvent.click(back);
    expect(goBack).toHaveBeenCalledTimes(1);
    expect(adapter.back).not.toHaveBeenCalled();
  });

  it("re-renders when the tab history moves", () => {
    const history = {
      canGoBack: false,
      canGoForward: false,
      goBack: vi.fn(),
      goForward: vi.fn(),
    };
    const { rerender } = renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <HistoryNavButtons history={history} />
      </NavigationProvider>,
    );
    expect(screen.getByRole("button", { name: "Go back" })).toBeDisabled();

    rerender(
      <NavigationProvider value={makeAdapter()}>
        <HistoryNavButtons history={{ ...history, canGoBack: true }} />
      </NavigationProvider>,
    );
    expect(screen.getByRole("button", { name: "Go back" })).toBeEnabled();
  });
});
