import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { InboxProjectConversation } from "./inbox-project-conversation";

const chat = vi.hoisted(() => ({ floatingChatEnabled: true }));
vi.mock("@multica/core/chat", () => ({
  useChatStore: (select: (state: typeof chat) => boolean) => select(chat),
}));
const push = vi.hoisted(() => vi.fn());
const project = vi.hoisted(() => ({ value: {} as Record<string, unknown> }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ projectDetail: (id: string) => `/acme/projects/${id}` }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectDetailOptions: () => ({ queryKey: ["project"], queryFn: async () => project.value }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push }),
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => <a href={href}>{children}</a>,
}));
vi.mock("../../projects/research-project-render-context", () => ({
  ResearchProjectRenderContextProvider: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock("../../projects/components/project-tree", () => ({
  ProjectTree: ({ managerIssueId, adaptive, focusMainChat, onOpenConsensus }: {
    managerIssueId: string; adaptive: boolean; focusMainChat: boolean; onOpenConsensus: (id: string) => void;
  }) => (
    <button data-adaptive={adaptive} data-main={focusMainChat} onClick={() => onOpenConsensus("e1")}>Tree {managerIssueId}</button>
  ),
}));

function open(mode: string) {
  project.value = { id: "p1", title: "Pausing", mode };
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <InboxProjectConversation wsId="ws" projectId="p1" managerIssueId="m1" focusRequest={0}
        leadingAction={<button>Back</button>} issueDetail={<p>Issue chat</p>} />
    </QueryClientProvider>,
  );
}

it("shows a Research project's tree with its main conversation and a link to the project", async () => {
  open("research");
  const tree = await screen.findByRole("button", { name: "Tree m1" });
  expect(tree).toHaveAttribute("data-adaptive", "true");
  expect(tree).toHaveAttribute("data-main", "true");
  expect(screen.getByText("Pausing")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Back" })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Open project" })).toHaveAttribute("href", "/acme/projects/p1?view=tree&chat=main");
  fireEvent.click(tree);
  expect(push).toHaveBeenCalledWith("/acme/projects/p1?view=consensus&entity=e1");
});

it.each([true, false])("reserves the launcher corner when floating chat is %s", async (enabled) => {
  chat.floatingChatEnabled = enabled;
  open("research");
  const pane = (await screen.findByRole("button", { name: "Tree m1" })).parentElement!;
  expect(pane.classList.contains("md:pb-chat-launcher")).toBe(enabled);
});

it("opens a Development manager notification as an issue", async () => {
  open("development");
  expect(await screen.findByText("Issue chat")).toBeInTheDocument();
  expect(screen.queryByText("Pausing")).toBeNull();
});
