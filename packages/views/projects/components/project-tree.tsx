"use client";

import { useCallback, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { PropositionTree } from "@multica/core/api/schemas";
import { agentListOptions } from "@multica/core/workspace/queries";
import { projectTreeOptions } from "@multica/core/projects/queries";
import { useProjectTreeScope } from "@multica/core/realtime";
import { useDefaultLayout } from "react-resizable-panels";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { ResizablePanelGroup, ResizablePanel, ResizableHandle } from "@multica/ui/components/ui/resizable";
import { Bot, MessageSquare, Network } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useT } from "../../i18n";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { buildNodeStates, buildNodeWaits, buildNodeWork } from "../../issues/components/proposition-graph-model";
import { IssueGraphView } from "../../issues/components/issue-graph-view";
import { resolveTreeNode } from "./tree-node-link";
import { FileDockLayout, useFileDock } from "./file-dock";
import { ProjectTreeConversation } from "./project-tree-conversation";
import { ProjectBranchDialog } from "./project-branch-dialog";
import { ProjectTreeReorganizeDialog } from "./project-tree-reorganize-dialog";

/** Narrower than this, the Inbox shows one full-height pane at a time. */
const SPLIT_MIN_WIDTH = 840;
/** Default share of the canvas beside the chat, in percent. */
const CANVAS_SHARE = 40;

export function ProjectTree({
  wsId,
  projectId,
  managerIssueId,
  managerRequest = 0,
  chatOnly = false,
  focusNodeId,
  focusMainChat = false,
  focusRequest = 0,
  onOpenSwimlanes,
  onOpenConsensus,
  onSelectNode,
  onClearFocus,
  adaptive = false,
}: {
  wsId: string;
  projectId: string;
  managerIssueId?: string | null;
  managerRequest?: number;
  chatOnly?: boolean;
  focusNodeId?: string | null;
  focusMainChat?: boolean;
  focusRequest?: number;
  onOpenSwimlanes?: (nodeId: string) => void;
  onOpenConsensus: (id: string) => void;
  onSelectNode: (id: string) => void;
  onClearFocus?: () => void;
  /** Follow the width of the surrounding pane instead of the window. */
  adaptive?: boolean;
}) {
  const { t } = useT("projects");
  const { data, isPending, isError, fetchStatus, refetch } = useQuery({
    ...projectTreeOptions(wsId, projectId),
    // Compute snapshots and issue-only edits can change without a Front event.
    refetchInterval: 10_000,
  });
  const stateUnavailable = isError || fetchStatus === "paused";
  const statuses = useIssueStatuses(wsId);
  const { categoryOf } = statuses;
  const nodeWork = useMemo(() => data && buildNodeWork(data, categoryOf), [data, categoryOf]);
  const nodeStates = useMemo(() => data && buildNodeStates(data), [data]);
  const nodeWaits = useMemo(() => data && buildNodeWaits(data), [data]);
  const { data: agents } = useQuery(agentListOptions(wsId));
  const agentNames = useMemo(() => new Map(agents?.map((agent) => [agent.id, agent.name])), [agents]);
  // Joins the project's scope (tree.front.updated) and reconciles the cached
  // tree with the server each time the scope is confirmed.
  useProjectTreeScope(wsId, projectId);
  const phone = useIsMobile();
  const [narrow, setNarrow] = useState(false);
  const measure = useCallback((element: HTMLDivElement | null) => {
    if (!element || !adaptive) return;
    const update = () => setNarrow(element.clientWidth < SPLIT_MIN_WIDTH);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, [adaptive]);
  const singlePane = phone || (adaptive && narrow);
  const layoutId = `multica_tree_${adaptive ? "pane_" : ""}${wsId}_${projectId}`;
  const focusKey = JSON.stringify([focusNodeId, focusMainChat, focusRequest, chatOnly]);
  // The canvas keeps its node selection while Main Agent is open.
  const [showManager, setShowManager] = useState(focusMainChat);
  const [focusMainComposer, setFocusMainComposer] = useState(false);
  // Keep both panels mounted so switching views preserves the draft and canvas.
  const [treeActive, setTreeActive] = useState(!focusNodeId && !focusMainChat && !chatOnly);
  const [lastManagerRequest, setLastManagerRequest] = useState(managerRequest);
  if (lastManagerRequest !== managerRequest) {
    setLastManagerRequest(managerRequest);
    setShowManager(true);
    setTreeActive(false);
  }
  const [referenceTarget, setReferenceTarget] = useState<string | null>(null);
  const [requestedFocus, setRequestedFocus] = useState(focusKey);
  const [selectedId, setSelectedId] = useState<string | null>(focusNodeId ?? null);
  // A focus request reopens Node conversation even for the selected node.
  const [conversationRequest, setConversationRequest] = useState(0);
  if (requestedFocus !== focusKey) {
    setRequestedFocus(focusKey);
    setReferenceTarget(null);
    setSelectedId(focusNodeId ?? null);
    setShowManager(focusMainChat);
    if (focusNodeId || focusMainChat || chatOnly) {
      setTreeActive(!chatOnly && !!focusNodeId && referenceTarget === focusNodeId);
      setConversationRequest((request) => request + 1);
    }
  }
  const [creatingRoot, setCreatingRoot] = useState(false);
  const [branchParentId, setBranchParentId] = useState<string | null>(null);
  // Held as a snapshot: a merge removes the source from the refreshed tree
  // before the dialog has reported the survivor.
  const [reorganizeNode, setReorganizeNode] = useState<PropositionTree["nodes"][number] | null>(null);
  const focusNode = (id: string) => {
    setShowManager(false);
    setSelectedId(id);
    setConversationRequest((request) => request + 1);
  };
  const openReference = (id: string) => {
    setReferenceTarget(id);
    focusNode(id);
    setTreeActive(true);
    onSelectNode(id);
  };
  const selected = resolveTreeNode(data, wsId, projectId, selectedId);
  const activeNode = showManager ? null : selected;
  const nodeUnavailable = !showManager && selectedId !== null && !selected;
  const conversationIssueId = activeNode ? activeNode.issue_id : managerIssueId;
  const conversationVisible = chatOnly || !singlePane || !treeActive;
  const fileDock = useFileDock(wsId,
    data && conversationVisible && !nodeUnavailable && conversationIssueId
      ? { kind: "issue", id: conversationIssueId }
      : null,
    projectId,
  );
  const canvas = useDefaultLayout({ id: `${layoutId}_${singlePane ? "vertical" : "horizontal"}` });
  // The browser saved the earlier default share without anyone choosing it.
  const canvasLayout = !singlePane && canvas.defaultLayout?.canvas === 48 ? undefined : canvas.defaultLayout;
  const branchParent = data?.nodes.find((node) => node.id === branchParentId);
  const clearNode = () => {
    setShowManager(false);
    setSelectedId(null);
    setTreeActive(true);
    onClearFocus?.();
  };

  if (isPending) return <Skeleton className="m-4 flex-1" />;
  if (!data) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-4 text-body text-muted-foreground">
        <p role="alert">{t(($) => $.tree.load_error)}</p>
        <Button variant="outline" onClick={() => void refetch()}>
          {t(($) => $.tree.retry)}
        </Button>
      </div>
    );
  }
  return (
    <div
      ref={measure}
      data-tree-split={singlePane ? "single" : "horizontal"}
      className="@container/tree flex min-h-0 min-w-0 flex-1 flex-col"
      onKeyDown={(event) => {
        if ((event.target as Element).closest("[role=dialog], [data-node-issues] [aria-expanded=true], [data-graph-panel][role=dialog]")) return;
        if (
          event.key !== "Escape" ||
          event.defaultPrevented ||
          event.nativeEvent.isComposing ||
          !selected ||
          branchParent ||
          creatingRoot ||
          reorganizeNode
        )
          return;
        event.preventDefault();
        event.stopPropagation();
        setFocusMainComposer(!managerIssueId && event.target instanceof HTMLTextAreaElement && !!event.target.closest("[data-testid=research-comment-composer]"));
        clearNode();
      }}
    >
      <FileDockLayout fileDock={fileDock}>
      {singlePane && !chatOnly && (
        <div className="shrink-0 border-b p-1">
          <div role="group" aria-label={t(($) => $.tree.canvas)}
            className="relative grid grid-cols-2" data-tree-mobile-panes>
            <span aria-hidden className={cn(
              "pointer-events-none absolute inset-y-0 start-0 w-1/2 rounded-lg bg-secondary motion-safe:transition-transform motion-safe:duration-150",
              !treeActive && "translate-x-full rtl:-translate-x-full",
            )} />
            <Button variant="ghost" aria-pressed={treeActive}
              className="relative aria-pressed:text-secondary-foreground aria-[pressed=false]:text-muted-foreground"
              onClick={() => setTreeActive(true)}>
              <Network /> {t(($) => $.tree.tab)}
            </Button>
            <Button variant="ghost" aria-pressed={!treeActive}
              className="relative aria-pressed:text-secondary-foreground aria-[pressed=false]:text-muted-foreground"
              onClick={() => setTreeActive(false)}>
              <MessageSquare /> {t(($) => $.tree.inspector.chat_tab)}
            </Button>
          </div>
        </div>
      )}
      <ResizablePanelGroup
        orientation={singlePane ? "vertical" : "horizontal"}
        // Keep the same chat composer and drafts when switching between Tree and Chat.
        className={cn("min-h-0 flex-1",
          chatOnly || (singlePane && !treeActive)
            ? "[&>[data-panel]:first-child]:hidden! [&>[data-separator]]:hidden!"
            : singlePane
              ? "[&>[data-panel]:last-child]:hidden! [&>[data-separator]]:hidden!"
              : undefined
        )}
        defaultLayout={canvasLayout}
        onLayoutChanged={canvas.onLayoutChanged}
      >
        <ResizablePanel
          id="canvas"
          minSize={adaptive && !singlePane ? 360 : "22%"}
          defaultSize={singlePane ? "38%" : `${CANVAS_SHARE}%`}
          className="flex min-h-0 min-w-0 flex-col"
        >
          <IssueGraphView
            tree={data}
            projectId={projectId}
            // The canvas frames itself once. Reframe when switching layouts.
            key={adaptive ? `${projectId}_${singlePane}` : projectId}
            nodeWork={nodeWork}
            stateUnavailable={stateUnavailable}
            statuses={statuses}
            agentNames={agentNames}
            selectedId={selected?.id ?? null}
            focusId={focusNodeId === selectedId ? selected?.id : null}
            focusRequest={focusRequest}
            canvasVisible={!chatOnly && (!singlePane || treeActive)}
            onSelectNode={(id) => {
              setShowManager(false);
              setSelectedId(id);
              // In a single pane, open the selected conversation immediately.
              setTreeActive(false);
              onSelectNode(id);
            }}
            onFocusNode={(id) => {
              focusNode(id);
              // Preserve the Front selection in Chat without refocusing the same marker.
              if (focusNodeId !== id) onSelectNode(id);
            }}
            onOpenReference={openReference}
            onBranch={setBranchParentId}
            onAddRoot={() => setCreatingRoot(true)}
          />
        </ResizablePanel>
        <ResizableHandle withHandle aria-label={t(($) => $.tree.resize_canvas)} />
        <ResizablePanel
          id="conversations"
          minSize={singlePane ? "36%" : adaptive ? 400 : "30%"}
          className={cn("flex min-h-0 min-w-0 flex-col bg-surface-raised",
            chatOnly ? "mx-auto w-full max-w-4xl!" : !singlePane && "border-l")}
        >
          <ProjectTreeConversation
            wsId={wsId}
            projectId={projectId}
            managerIssueId={managerIssueId}
            pinTrigger={fileDock.trigger}
            node={activeNode}
            nodeUnavailable={nodeUnavailable}
            workStatus={activeNode ? nodeWork?.get(activeNode.id)?.status : undefined}
            workState={activeNode ? (stateUnavailable && ["running", "pending"].includes(activeNode.status) ? "unknown" : nodeStates?.get(activeNode.id)) : undefined}
            resourceWaits={activeNode ? nodeWaits?.get(activeNode.id) : undefined}
            tree={data}
            conversationRequest={conversationRequest}
            focusComposer={!activeNode && focusMainComposer}
            onComposerFocused={() => setFocusMainComposer(false)}
            onBack={clearNode}
            onOpenReference={openReference}
            onBranch={setBranchParentId}
            onReorganize={(id) => setReorganizeNode(data.nodes.find((node) => node.id === id) ?? null)}
            onOpenSwimlanes={onOpenSwimlanes}
            onOpenConsensus={onOpenConsensus}
            targetSwitch={selected && (
              <Button size="sm" variant="outline" onClick={() => setShowManager(!showManager)}>
                {showManager ? <MessageSquare /> : <Bot />}
                {showManager ? t(($) => $.tree.conversation.node_title) : t(($) => $.tree.conversation.main_title)}
              </Button>
            )}
          />
        </ResizablePanel>
      </ResizablePanelGroup>
      </FileDockLayout>
      {reorganizeNode && (
        <ProjectTreeReorganizeDialog
          wsId={wsId}
          projectId={projectId}
          tree={data}
          node={reorganizeNode}
          onClose={() => setReorganizeNode(null)}
          onDone={(id) => {
            setReorganizeNode(null);
            focusNode(id);
            onSelectNode(id);
          }}
        />
      )}
      {creatingRoot && (
        <ProjectBranchDialog
          wsId={wsId}
          projectId={projectId}
          onClose={() => setCreatingRoot(false)}
          onCreated={(id) => {
            focusNode(id);
            onSelectNode(id);
            setTreeActive(false);
          }}
        />
      )}
      {branchParent && (
        <ProjectBranchDialog
          wsId={wsId}
          projectId={projectId}
          parent={branchParent}
          onClose={() => setBranchParentId(null)}
        />
      )}
    </div>
  );
}
