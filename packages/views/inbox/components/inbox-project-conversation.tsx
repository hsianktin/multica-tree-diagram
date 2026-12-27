"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { FolderOpen } from "lucide-react";
import { useChatStore } from "@multica/core/chat";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectDetailOptions } from "@multica/core/projects/queries";
import { buttonVariants } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { PAGE_GUTTER } from "../../layout/page-header";
import { AppLink, useNavigation } from "../../navigation";
import { ResearchProjectRenderContextProvider } from "../../projects/research-project-render-context";
import { ProjectTree } from "../../projects/components/project-tree";

/**
 * A manager notification next to the Inbox list: a Research project's node
 * canvas with the Main Agent conversation. Development projects have no tree,
 * so their manager issue opens like any other issue.
 */
export function InboxProjectConversation({ wsId, projectId, managerIssueId, focusRequest, leadingAction, issueDetail }: {
  wsId: string;
  projectId: string;
  managerIssueId: string;
  /** Changes when the open row is clicked again, which returns to Main Agent. */
  focusRequest: number;
  leadingAction?: ReactNode;
  issueDetail: ReactNode;
}) {
  const { t } = useT("inbox");
  const paths = useWorkspacePaths();
  const floatingChat = useChatStore((state) => state.floatingChatEnabled);
  const { push } = useNavigation();
  const { data: project, isPending } = useQuery(projectDetailOptions(wsId, projectId));
  if (!isPending && project?.mode !== "research") return issueDetail;

  const projectHref = (view: string, selection: Record<string, string>) =>
    `${paths.projectDetail(projectId)}?${new URLSearchParams({ view, ...selection })}`;
  return (
    // Phone layouts already reserve space inside the composer and canvas.
    <div className={cn("flex min-h-0 flex-1 flex-col", floatingChat && "md:pb-chat-launcher")}>
      <div className={cn("flex h-12 shrink-0 items-center gap-2 border-b", PAGE_GUTTER)}>
        {leadingAction}
        <h2 className="min-w-0 flex-1 truncate text-body font-medium">{project?.title}</h2>
        <AppLink href={projectHref("tree", { chat: "main" })}
          className={buttonVariants({ variant: "outline", size: "sm" })}>
          <FolderOpen /> {t(($) => $.detail.open_project)}
        </AppLink>
      </div>
      {project ? (
        <ResearchProjectRenderContextProvider projectId={projectId}>
          <ProjectTree
            adaptive
            wsId={wsId}
            projectId={projectId}
            managerIssueId={managerIssueId}
            focusMainChat
            focusRequest={focusRequest}
            // Selecting a node stays inside this pane; the URL names the row.
            onSelectNode={() => {}}
            onOpenSwimlanes={(node) => push(projectHref("swimlanes", { node }))}
            onOpenConsensus={(entity) => push(projectHref("consensus", { entity }))}
          />
        </ResearchProjectRenderContextProvider>
      ) : <Skeleton className="m-4 flex-1" />}
    </div>
  );
}
