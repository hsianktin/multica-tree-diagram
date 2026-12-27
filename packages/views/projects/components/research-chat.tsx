"use client";

import { useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PropositionTree } from "@multica/core/api/schemas";
import { issueDetailOptions } from "@multica/core/issues/queries";
import type { ResearchHistoryScope } from "@multica/core/projects/research-history";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { IssueDetail } from "../../issues/components/issue-detail";
import { LoadPreviousBar } from "../../issues/components/load-previous-bar";
import { useConversationScroll } from "../../issues/hooks/use-conversation-scroll";
import { LoadError } from "./project-linked-conversation";
import { ProjectChatMessage } from "./project-chat-messages";
import { ResearchChatInput, ResearchSendStatus, useUnlinkedResearchHistory } from "./research-chat-input";

interface ResearchChatProps {
  scope: ResearchHistoryScope;
  tree: PropositionTree;
  target?: string;
  /** Where a linked issue puts its link and controls. */
  actionsContainer?: HTMLElement | null;
  focusComposer?: boolean;
  onComposerFocused?: () => void;
}

export function ResearchChat(props: ResearchChatProps) {
  const { scope, target } = props;
  const { t } = useT("projects");
  const { data: issue, isPending, isError } = useQuery({
    ...issueDetailOptions(scope.workspaceId, scope.issueId ?? ""),
    enabled: !!scope.issueId,
  });
  if (scope.issueId && isPending) return <p className="p-3">{t(($) => $.tree.conversation.loading)}</p>;
  const validIssue = !isError && issue && issue.id === scope.issueId &&
    issue.workspace_id === scope.workspaceId && issue.project_id === scope.projectId;
  if (validIssue) {
    return (
      <IssueDetail issueId={issue.id} defaultSidebarOpen={false}
        researchTarget={{ projectId: scope.projectId, nodeId: scope.nodeId, title: target, actionsContainer: props.actionsContainer }} />
    );
  }
  return <ResearchChatWithoutIssue {...props} scope={{ ...scope, issueId: null }} />;
}

function ResearchChatWithoutIssue({ scope, tree, target, focusComposer, onComposerFocused }: ResearchChatProps) {
  const { t } = useT("projects");
  const { t: issues } = useT("issues");
  const history = useUnlinkedResearchHistory(scope);
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  const source = history.research.history;
  const { atEnd, release, scrollToEnd } = useConversationScroll({
    restoreKey: JSON.stringify([scope.workspaceId, scope.projectId, scope.nodeId]),
    scrollContainerEl: container,
    ready: !source.isPending,
  });
  const anchor = useRef<{ id: string; top: number } | null>(null);
  function findRow(id: string) {
    return container?.querySelector(`[data-conversation-row="${CSS.escape(id)}"]`);
  }
  const first = history.rows[0]?.key;
  useLayoutEffect(() => {
    if (!container || !anchor.current || anchor.current.id === first) return;
    const row = container.querySelector(`[data-conversation-row="${CSS.escape(anchor.current.id)}"]`);
    if (row) container.scrollTop += row.getBoundingClientRect().top - anchor.current.top;
    anchor.current = null;
  }, [container, first]);

  return (
    <>
      <div className="relative flex min-h-0 flex-1 flex-col">
        <div ref={setContainer} role="log" aria-label={target ?? t(($) => $.tree.conversation.main_title)}
          className="min-h-0 flex-1 overflow-auto p-3">
          <div>
            {source.isPending && <p>{t(($) => $.tree.conversation.loading)}</p>}
            {source.isError && <LoadError retry={() => void source.refetch()} />}
            {source.isSuccess && history.rows.length === 0 && (
              <p className="text-body text-muted-foreground">
                {scope.nodeId ? t(($) => $.tree.conversation.node_empty) : t(($) => $.tree.conversation.main_empty)}
              </p>
            )}
            {history.hasPrevious && (
              <LoadPreviousBar status={history.research.previousStatus} onClick={() => {
                const row = first && findRow(first);
                anchor.current = row && first ? { id: first, top: row.getBoundingClientRect().top } : null;
                release();
                void history.loadPrevious();
              }} />
            )}
            <ol className="space-y-5">
              {history.rows.map((row) => row.source === "research" && (
                <ProjectChatMessage key={row.key} rowId={row.key} message={row.message} tree={tree}>
                  {row.pending && <ResearchSendStatus scope={scope} onSend={scrollToEnd} />}
                </ProjectChatMessage>
              ))}
            </ol>
          </div>
        </div>
        {!atEnd && <Button className="absolute bottom-3 left-1/2 -translate-x-1/2 rounded-full" size="sm" variant="outline" onClick={scrollToEnd}>
          {issues(($) => $.detail.jump_to_latest)}
        </Button>}
      </div>
      <div className="shrink-0 border-t px-3 pt-3 pb-chat-launcher">
        <ResearchChatInput scope={scope} target={target} onSend={scrollToEnd}
          autoFocus={focusComposer} onFocused={onComposerFocused} />
      </div>
    </>
  );
}
