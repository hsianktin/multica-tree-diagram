import { expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { NavigationProvider } from "../../navigation";
import { IssueDetailRoute } from "./issue-detail-route";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("@multica/core/issues/canonical-id", () => ({
  useCanonicalIssue: () => ({ canonicalId: "issue-1", issue: { identifier: "TRS-1" }, isResolving: false, notFound: false }),
}));
vi.mock("./issue-detail", () => ({
  IssueDetail: ({ highlightCommentId }: { highlightCommentId?: string }) => <p>target: {highlightCommentId ?? "none"}</p>,
  IssueDetailSkeleton: () => null,
  IssueNotFound: () => null,
}));

// An in-app link updates the URL after this route has mounted and fires no
// `hashchange`, and a desktop tab has no hash on `window` at all. The
// navigation adapter is the only place the fragment always arrives.
it("follows the comment link the navigation adapter reports", () => {
  const route = (hash: string) => (
    <NavigationProvider
      value={{
        push: vi.fn(), replace: vi.fn(), back: vi.fn(), pathname: "/acme/issues/TRS-1",
        searchParams: new URLSearchParams(), hash, getShareableUrl: (path) => path,
      }}
    >
      <IssueDetailRoute routeId="TRS-1" />
    </NavigationProvider>
  );
  const view = render(route(""));
  expect(screen.getByText("target: none")).toBeInTheDocument();
  view.rerender(route("#comment-c1"));
  expect(screen.getByText("target: c1")).toBeInTheDocument();
  view.rerender(route("#comment-c2"));
  expect(screen.getByText("target: c2")).toBeInTheDocument();
});
