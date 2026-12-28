"use client";

import { useId, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PropositionTree } from "@multica/core/api/schemas";
import { projectMessagesOptions } from "@multica/core/projects/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { ArrowLeft, ChartNoAxesGantt, FolderTree, Plus } from "lucide-react";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { ProjectIssueContext } from "./project-linked-conversation";
import { ResearchChat } from "./research-chat";
import { treeNodeHref } from "./tree-node-link";
import { branchRelations, type NodeWork } from "../../issues/components/proposition-graph-model";
import { CopyNodeLinkButton, ProjectNodeConsensus, ProjectNodeLogs, ProjectNodeOverview, type SummaryDraft } from "./project-node-inspector";
import { ProjectNodeProof } from "./project-node-proof";
import { ProjectNodeReferences } from "./project-node-references";
import { IssueProgress } from "../../issues/components/issue-progress";

export function ProjectTreeConversation({
  wsId,
  projectId,
  managerIssueId,
  node,
  nodeUnavailable = false,
  tree,
  workStatus,
  workState,
  resourceWaits,
  conversationRequest = 0,
  focusComposer = false,
  onComposerFocused,
  onBack,
  onBranch,
  onReorganize,
  onOpenReference,
  onOpenSwimlanes,
  onOpenConsensus,
  targetSwitch,
  pinTrigger,
}: {
  wsId: string;
  projectId: string;
  managerIssueId?: string | null;
  node: PropositionTree["nodes"][number] | null;
  nodeUnavailable?: boolean;
  tree: PropositionTree;
  workStatus?: NodeWork["status"];
  workState?: string;
  resourceWaits?: import("@multica/core/api/schemas").AgentWaitingEvent[];
  /** Each change reopens the Node conversation tab for the current node. */
  conversationRequest?: number;
  focusComposer?: boolean;
  onComposerFocused?: () => void;
  onBack: () => void;
  targetSwitch?: ReactNode;
  pinTrigger?: ReactNode;
  onBranch: (id: string) => void;
  /** Move, merge or convert the selected node; omitted where it cannot change. */
  onReorganize?: (id: string) => void;
  onOpenReference?: (id: string) => void;
  onOpenSwimlanes?: (id: string) => void;
  onOpenConsensus: (id: string) => void;
}) {
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  const nodeId = node?.id ?? null;
  const nodeHref = nodeId ? treeNodeHref(paths.projectDetail(projectId), nodeId) : null;
  // Only the assigned issue owns this conversation. Inherited work remains
  // available as context, without mixing its comments into the manager thread.
  const issueId = node ? node.issue_id : managerIssueId;
  const scope = nodeId ?? "main";
  const [summaries, setSummaries] = useState<Record<string, SummaryDraft | undefined>>({});
  // Every change of target (another node, the main view) or a new focus
  // request from the HUD returns the inspector to Node conversation.
  const tabKey = `${scope}:${conversationRequest}`;
  const [tab, setTab] = useState("conversation");
  const [tabFor, setTabFor] = useState(tabKey);
  if (tabFor !== tabKey) {
    setTabFor(tabKey);
    setTab("conversation");
  }
  const { data: messages, isPending, isError, refetch } = useQuery({
    ...projectMessagesOptions(wsId, projectId, nodeId),
    enabled: !!node && tab === "logs",
  });
  const headingId = useId();
  const [issueActions, setIssueActions] = useState<HTMLElement | null>(null);
  const issueActionsSlot = (
    <div ref={setIssueActions} data-issue-actions className="flex shrink-0 items-center gap-1 empty:hidden" />
  );

  // Keep drafts mounted, but never offer the main composer for a stale node link.
  if (nodeUnavailable) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-4 text-body text-muted-foreground">
        <p role="alert">{t(($) => $.tree.conversation.node_not_found)}</p>
        <Button variant="outline" onClick={onBack}>{t(($) => $.tree.conversation.back)}</Button>
      </div>
    );
  }

  const conversation = (
    <ResearchChat key={JSON.stringify([wsId, projectId, nodeId, issueId])}
      scope={{ workspaceId: wsId, projectId, nodeId, issueId: issueId ?? null }}
      tree={tree} actionsContainer={issueActions}
      target={node?.title} focusComposer={focusComposer} onComposerFocused={onComposerFocused} />
  );

  return (
    <section
      aria-labelledby={headingId}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-surface-raised"
    >
      <header className="flex min-w-0 items-center gap-2 border-b px-3 py-1.5">
        {node && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            title={t(($) => $.tree.conversation.back)}
            aria-label={t(($) => $.tree.conversation.back)}
            onClick={onBack}
          >
            <ArrowLeft />
          </Button>
        )}
        <h2 id={headingId} className="min-w-0 flex-1 truncate text-body font-semibold" title={node?.title}>
          {node && nodeHref ? (
            <AppLink
              href={nodeHref}
              className="hover:underline"
              onClick={(event) => {
                if (!event.metaKey && !event.ctrlKey && !event.shiftKey) setTab("conversation");
              }}
            >
              {node.title}
            </AppLink>
          ) : t(($) => $.tree.conversation.main_title)}
        </h2>
        {!node && issueActionsSlot}
        {targetSwitch}
        {pinTrigger}
        {nodeHref && <CopyNodeLinkButton href={nodeHref} />}
        {node && onOpenSwimlanes && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t(($) => $.telemetry.open_node_lane)}
            title={t(($) => $.telemetry.open_node_lane)}
            onClick={() => onOpenSwimlanes(node.id)}
          >
            <ChartNoAxesGantt />
          </Button>
        )}
        {node?.parent_node_id && onReorganize && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t(($) => $.tree.reorganize.action_on_node, { title: node.title })}
            title={t(($) => $.tree.reorganize.action_button)}
            onClick={() => onReorganize(node.id)}
          >
            <FolderTree />
          </Button>
        )}
        {node && branchRelations(node).length > 0 && (
          <Button size="sm" variant="outline" onClick={() => onBranch(node.id)}>
            <Plus /> <span className="max-sm:sr-only">{t(($) => $.tree.branch.action)}</span>
          </Button>
        )}
      </header>
      {node ? (
        <Tabs
          key={node.id}
          value={tab}
          onValueChange={(value) => setTab(String(value))}
          className="min-h-0 flex-1 gap-0">
          <div className="flex shrink-0 items-center gap-2 overflow-x-auto border-b px-2 py-1">
            <TabsList className="shrink-0 grow" aria-label={t(($) => $.tree.inspector.label)}>
              <TabsTrigger value="conversation" className="text-caption" aria-label={t(($) => $.tree.conversation.node_title)}>
                {t(($) => $.tree.inspector.chat_tab)}
              </TabsTrigger>
              <TabsTrigger value="overview" className="text-caption" aria-label={t(($) => $.tree.inspector.overview)}>
                {t(($) => $.tree.inspector.overview_tab)}
              </TabsTrigger>
              <TabsTrigger value="consensus" className="text-caption">{t(($) => $.tree.inspector.consensus)}</TabsTrigger>
              {node.issue_id && node.parent_node_id && (
                <TabsTrigger value="progress" className="text-caption">{t(($) => $.tree.progress.tab)}</TabsTrigger>
              )}
              <TabsTrigger value="logs" className="text-caption">{t(($) => $.tree.inspector.logs)}</TabsTrigger>
            </TabsList>
            {issueActionsSlot}
          </div>
          <TabsContent value="conversation" className="min-h-0 flex-col not-data-hidden:flex">
            {conversation}
          </TabsContent>
          <TabsContent value="overview" className="min-h-0 overflow-y-auto p-3">
            <ProjectNodeOverview node={node} workStatus={workStatus} workState={workState} resourceWaits={resourceWaits} hasProof={!!tree.proofs?.[node.id]} draft={summaries[node.id]}
              onDraft={(value) => setSummaries((current) => ({ ...current, [node.id]: value }))} />
            <ProjectNodeProof key={`proof:${node.id}`} node={node} tree={tree} onOpenNode={onOpenReference} />
            <ProjectNodeReferences key={`references:${node.id}`} node={node} tree={tree} onOpenNode={onOpenReference} />
            {tree.issue_activity?.filter((row) => row.node_id === node.id && row.issue_id !== issueId).map((row) => (
              <ProjectIssueContext key={row.issue_id} wsId={wsId} projectId={projectId} issueId={row.issue_id}
                manager={row.binding === "manager"} activity={row} />
            ))}
          </TabsContent>
          <TabsContent value="consensus" className="min-h-0 overflow-y-auto p-3">
            <ProjectNodeConsensus wsId={wsId} projectId={projectId} nodeId={node.id} onOpenConsensus={onOpenConsensus} />
          </TabsContent>
          {tab === "progress" && node.issue_id && node.parent_node_id && (
            <TabsContent value="progress" className="min-h-0 overflow-y-auto p-3">
              <IssueProgress wsId={wsId} target={{ projectId, nodeId: node.id, issueId: node.issue_id }} />
            </TabsContent>
          )}
          <TabsContent value="logs" className="min-h-0 overflow-y-auto p-3">
            {isPending ? <p>{t(($) => $.tree.inspector.loading_logs)}</p> : isError ? <Button onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button> : <ProjectNodeLogs messages={messages ?? []} />}
          </TabsContent>
        </Tabs>
      ) : conversation}
    </section>
  );
}
