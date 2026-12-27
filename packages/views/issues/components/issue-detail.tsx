"use client";

import {
  issueBehavesAs,
  issueBehavesAsAny,
  issueStatusCategory,
} from "@multica/core/issues";
import { ProjectComputeActivity } from "../../compute/compute-activity";
import { IssueInputScheduleHint } from "./issue-input-schedule-hint";
import { useStatusLabel } from "../utils/status-label";
import { formatActivity } from "../utils/format-activity";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useId, useState, useEffect, useCallback, useLayoutEffect, useMemo, useRef, memo, Fragment, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { AppLink, useBackOrReplace } from "../../navigation";
import {
  Archive,
  ArrowDown,
  Calendar,
  CalendarClock,
  CalendarDays,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  CircleCheck,
  Milestone,
  MoreHorizontal,
  Link2,
  Network,
  PanelRightOpen,
  PanelRightClose,
  Plus,
  SlidersHorizontal,
  Tag,
  Unlink,
  Users,
  ArrowUpRight,
} from "lucide-react";
import { BreadcrumbHeader, type BreadcrumbSegment } from "../../layout/breadcrumb-header";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button } from "@multica/ui/components/ui/button";
import { ResizablePanelGroup, ResizablePanel, ResizableHandle } from "@multica/ui/components/ui/resizable";
import { Sheet, SheetContent, SheetTitle } from "@multica/ui/components/ui/sheet";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { ContentEditor, type ContentEditorRef, ReadonlyContent, TitleEditor, type TitleEditorRef, useFileDropZone, FileDropOverlay, useLazyEditor, useEditorUpload, ImageSequenceProvider } from "../../editor";
import { collectImageSequence, type ImageSequenceBlock } from "@multica/core/attachments/image-sequence";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from "@multica/ui/components/ui/dropdown-menu";
import { Popover, PopoverTrigger, PopoverContent } from "@multica/ui/components/ui/popover";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Command, CommandInput, CommandList, CommandEmpty, CommandGroup, CommandItem } from "@multica/ui/components/ui/command";
import { AvatarGroup, AvatarGroupCount } from "@multica/ui/components/ui/avatar";
import { ActorAvatar } from "../../common/actor-avatar";
import { PropRow } from "../../common/prop-row";
import { PropertyIcon } from "../../common/property-icon";
import type { Attachment, Issue, IssueProperty, IssueStatus, IssueStatusCategory, IssuePriority, TimelineEntry, UpdateIssueRequest } from "@multica/core/types";
import { contentReferencesAttachment } from "@multica/core/types";
import { formatDateOnly, isPastDateOnly } from "@multica/core/issues/date";
import { useUpdateIssue } from "@multica/core/issues/mutations";
import { toast } from "sonner";
import { errorCode } from "@multica/core/api";
import { StatusIcon, PriorityIcon, StatusPicker, PriorityPicker, StagePicker, StartDatePicker, DueDatePicker, AssigneePicker, LabelPicker } from ".";
import { maxSiblingStage } from "./pickers/stage-picker";
import { CustomPropertyValueEditor, CustomPropertyValueDisplay } from "./pickers/custom-property-picker";
import { Switch } from "@multica/ui/components/ui/switch";
import { IssueActionsDropdown, useIssueActions, IssueActionsContextMenu, IssueContextMenuProvider } from "../actions";
import { LabelChip } from "../../labels/label-chip";
import { usePublishIssueProgressMilestone } from "@multica/core/projects/mutations";
import { IssueProgress, IssueProgressPicker } from "./issue-progress";
import { IssueAgentActivityIndicator } from "./issue-agent-activity-indicator";
import { SubIssuesAgentWorkingChip } from "./sub-issues-agent-working-chip";
import { InlineMathText } from "./inline-math-text";
import { ProjectPicker } from "../../projects/components/project-picker";
import { LocalDirectoryHint } from "../../projects/components/local-directory-hint";
import { CommentMessage } from "./comment-card";
import { SourceContextBadge } from "./source-context-viewer";
import { RevisionConflictCompare } from "./revision-conflict-compare";
import { CommentInput, type CommentInputHandle } from "./comment-input";
import { CurrentIssueRenderContextProvider } from "../current-issue-render-context";
import { ResearchProjectRenderContextProvider } from "../../projects/research-project-render-context";
import { CommentsFoldBar, ResolvedThreadBar } from "./resolved-thread-bar";
import { buildIssueConversation, contiguousTimeline, type ConversationItem } from "./issue-conversation";
import { LiveIssueRuns } from "./live-issue-runs";
import {
  earlierWindowStart,
  effectiveWindowStart,
  timelineWindowStart,
} from "./timeline-window";
import { getShortcut, shortcutMatchesEvent } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { ThreadMinimap } from "./thread-minimap";
import { ThreadNavPanel, mentionsUser, type ThreadNavThread } from "./thread-nav-panel";
import { IssueAgentHeaderChip } from "./issue-agent-header-chip";
import { ComputePopover } from "../../compute/compute-popover";
import { ExecutionLogSection } from "./execution-log-section";
import { QuickActionsSection } from "./quick-actions-section";
import { PluginPanelSection } from "../../plugins";
import { PullRequestList } from "./pull-request-list";
import { useGitHubSettings } from "@multica/core/github";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { FileDockLayout, useFileDock } from "../../projects/components/file-dock";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { useWorkspaceId } from "@multica/core/hooks";
import { useRecentContextStore } from "@multica/core/chat";
import { useModalStore } from "@multica/core/modals";
import { issueKeys, issueListOptions, issueDetailOptions, childIssuesOptions, childIssueProgressOptions, issueAttachmentsOptions } from "@multica/core/issues/queries";
import { projectDetailOptions, projectTreeOptions } from "@multica/core/projects/queries";
import { useResearchHistory, type ResearchHistoryScope } from "@multica/core/projects/research-history";
import { ProjectChatMessage } from "../../projects/components/project-chat-messages";
import { ProjectManagerMemoryButton, ProjectManagerProperty } from "../../projects/components/project-manager-section";
import { useProjectTreeScope } from "@multica/core/realtime";
import { treeNodeHref } from "../../projects/components/tree-node-link";
import { IssueProjectConversation } from "../../projects/components/project-linked-conversation";
import { ProjectIcon } from "../../projects/components/project-icon";
import { issueLabelsOptions } from "@multica/core/labels";
import { propertyListOptions } from "@multica/core/properties";
import { memberListOptions, agentListOptions } from "@multica/core/workspace/queries";
import {
  selectExpandedResolved,
  selectTimelineWindowAnchor,
  useRecentIssuesStore,
  useResolvedExpandStore,
  useTimelineWindowStore,
  useSubIssuesCollapseStore,
  useSubIssueDisplayStore,
  SUB_ISSUE_ROW_PROPERTY_KEYS,
  type SubIssueRowProperties,
  type SubIssueRowPropertyKey,
} from "@multica/core/issues/stores";
import { useIssueSelectionStore } from "@multica/core/issues/stores/selection-store";
import { BatchActionToolbar } from "./batch-action-toolbar";
import { useIssueTimeline } from "../hooks/use-issue-timeline";
import { LoadPreviousBar } from "./load-previous-bar";
import { TimelineBar } from "./timeline-bar";
import { useIssueReactions } from "../hooks/use-issue-reactions";
import { useIssueSubscribers } from "../hooks/use-issue-subscribers";
import { ReactionBar } from "@multica/ui/components/common/reaction-bar";
import { useTimeAgo } from "../../i18n";
import {
  useRestoredScrollOffset,
  useRestoredScrollRef,
  useRestoredViewState,
  useViewStateWriter,
} from "../../platform";
import { cn } from "@multica/ui/lib/utils";
import { PAGE_GUTTER } from "../../layout/page-header";

import { ProgressRing } from "./progress-ring";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { useT } from "../../i18n";
import { useIssueSidebarToggle } from "../hooks/use-issue-sidebar-toggle";
import { useConversationScroll } from "../hooks/use-conversation-scroll";
import { useInPageFind } from "../hooks/use-in-page-find";
import { FindBar } from "./find-bar";
import {
  AnimatedRightSidebar,
  getAnimatedRightSidebarInitialOpen,
  rightSidebarPanelMotionProps,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "../../layout/animated-right-sidebar";

/**
 * Memento entry recording that the comment-highlight deep link for this
 * issue already landed on the current route (value: the consumed comment
 * id). Lets a remount that merely restores the view (tab switch back) skip
 * the jump-and-highlight, while a fresh selection — which clears the entry
 * (see InboxPage.handleSelect) — runs it again.
 */
export function issueHighlightMementoKey(issueId: string): string {
  return `highlight:${issueId}`;
}

// Shared by the subscribe button and the unsubscribe menu trigger so the two
// stay one control visually — they occupy the same slot and only differ in
// what a click does.
const SUBSCRIPTION_ACTION_CLASS =
  "text-caption text-muted-foreground hover:text-foreground transition-colors disabled:pointer-events-none disabled:opacity-50";

function SubscriberPopoverContent({
  members,
  agents,
  subscribers,
  toggleSubscriber,
  togglesDisabled,
  t,
}: {
  members: { user_id: string; name: string }[];
  agents: { id: string; name: string; archived_at?: string | null }[];
  subscribers: { user_type: string; user_id: string }[];
  toggleSubscriber: (id: string, type: "member" | "agent", subscribed: boolean) => void;
  /**
   * Every checkbox here is drawn from `subscribers`, which defaults to an empty
   * list until the query resolves — so an unresolved query renders everyone as
   * unsubscribed. Acting on that is not a harmless no-op: an explicit subscribe
   * rewrites the target's reason to 'manual' and clears any opt-out scope
   * (server/pkg/db/queries/subscriber.sql), which would quietly discard a
   * delegated subscription or someone's deliberate opt-out. So these rows wait
   * for a real answer, not just for the in-flight mutation (MUL-5714).
   */
  togglesDisabled: boolean;
  t: ActivityT;
}) {
  const [search, setSearch] = useState("");
  const q = search.trim().toLowerCase();

  const uniqueMembers = members.filter((m, i, arr) => arr.findIndex((x) => x.user_id === m.user_id) === i);
  const activeAgents = agents.filter((a) => !a.archived_at);

  const filteredMembers = q
    ? uniqueMembers.filter((m) => m.name.toLowerCase().includes(q) || matchesPinyin(m.name, q))
    : uniqueMembers;
  const filteredAgents = q
    ? activeAgents.filter((a) => a.name.toLowerCase().includes(q) || matchesPinyin(a.name, q))
    : activeAgents;

  return (
    <PopoverContent align="end" className="w-64 p-0">
      <Command shouldFilter={false}>
        <CommandInput
          placeholder={t(($) => $.detail.change_subscribers_placeholder)}
          value={search}
          onValueChange={setSearch}
        />
        <CommandList className="max-h-64">
          {filteredMembers.length === 0 && filteredAgents.length === 0 && (
            <CommandEmpty>{t(($) => $.detail.no_subscribers_results)}</CommandEmpty>
          )}
          {filteredMembers.length > 0 && (
            <CommandGroup heading={t(($) => $.detail.members_group)}>
              {filteredMembers.map((m) => {
                const sub = subscribers.find((s) => s.user_type === "member" && s.user_id === m.user_id);
                const isSubbed = !!sub;
                return (
                  <CommandItem
                    key={`member-${m.user_id}`}
                    onSelect={() => toggleSubscriber(m.user_id, "member", isSubbed)}
                    disabled={togglesDisabled}
                    className="flex items-center gap-2.5"
                  >
                    <Checkbox checked={isSubbed} className="pointer-events-none" />
                    <ActorAvatar actorType="member" actorId={m.user_id} size="md" />
                    <span className="truncate flex-1">{m.name}</span>
                  </CommandItem>
                );
              })}
            </CommandGroup>
          )}
          {filteredAgents.length > 0 && (
            <CommandGroup heading={t(($) => $.detail.agents_group)}>
              {filteredAgents.map((a) => {
                const sub = subscribers.find((s) => s.user_type === "agent" && s.user_id === a.id);
                const isSubbed = !!sub;
                return (
                  <CommandItem
                    key={`agent-${a.id}`}
                    onSelect={() => toggleSubscriber(a.id, "agent", isSubbed)}
                    disabled={togglesDisabled}
                    className="flex items-center gap-2.5"
                  >
                    <Checkbox checked={isSubbed} className="pointer-events-none" />
                    <ActorAvatar actorType="agent" actorId={a.id} size="md" showStatusDot />
                    <span className="truncate flex-1">{a.name}</span>
                  </CommandItem>
                );
              })}
            </CommandGroup>
          )}
        </CommandList>
      </Command>
    </PopoverContent>
  );
}

function shortDate(date: string | null): string {
  if (!date) return "—";
  return formatDateOnly(date, { month: "short", day: "numeric" }, "en-US");
}

type ActivityT = ReturnType<typeof useT<"issues">>["t"];

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Sidebar progressive disclosure
// ---------------------------------------------------------------------------
//
// Properties shown in the sidebar split into two groups:
//   - core: always rendered (status / assignee / project)
//   - optional: rendered only when the issue has a value for that field OR
//     the user explicitly added it via "+ Add property" in this session
//     (priority / due_date / labels)
//
// Parent is not in either group — it has its own standalone section below
// the Properties block, rendered only when the issue actually has a parent.
//
// `OPTIONAL_PROP_KEYS` is the open set — adding a new optional field
// means appending here, wiring its row in the JSX switch below, and
// adding a locale key. The picker, visibility rules, and add-property
// menu all flow from this one list.
// `stage` is only meaningful for a sub-issue (relative to its siblings), so
// its row and add-property entry are gated on `issue.parent_issue_id` at the
// render site below — it stays in this list so seeding/visibility flow through
// the same machinery as the other optional props.
const OPTIONAL_PROP_KEYS = ["priority", "stage", "start_date", "due_date", "labels"] as const;
type OptionalPropKey = (typeof OPTIONAL_PROP_KEYS)[number];

function isOptionalPropSet(
  issue: Issue,
  key: OptionalPropKey,
  attachedLabelsCount: number,
): boolean {
  switch (key) {
    case "priority":
      return issue.priority !== "none";
    case "stage":
      return issue.stage !== null && issue.stage !== undefined;
    case "start_date":
      return !!issue.start_date;
    case "due_date":
      return !!issue.due_date;
    case "labels":
      return attachedLabelsCount > 0;
  }
}

// groupSubIssuesByStage orders a parent's children for display: staged groups
// ascending by stage, then the unstaged group (stage === null) last. Callers
// render a per-group stage header only when the set is actually staged.
export function groupSubIssuesByStage(
  children: Issue[],
): { stage: number | null; items: Issue[] }[] {
  const byStage = new Map<number, Issue[]>();
  const unstaged: Issue[] = [];
  for (const c of children) {
    if (c.stage != null) {
      const arr = byStage.get(c.stage);
      if (arr) arr.push(c);
      else byStage.set(c.stage, [c]);
    } else {
      unstaged.push(c);
    }
  }
  const groups: { stage: number | null; items: Issue[] }[] = [...byStage.keys()]
    .sort((a, b) => a - b)
    .map((s) => ({ stage: s, items: byStage.get(s) as Issue[] }));
  if (unstaged.length > 0) groups.push({ stage: null, items: unstaged });
  return groups;
}

// "Show earlier" control above a lazily windowed timeline (DEMO1-1388).
function ShowEarlierBar({
  hiddenMessages,
  onClick,
}: {
  hiddenMessages: number;
  onClick: () => void;
}) {
  const { t } = useT("issues");
  return (
    <TimelineBar icon={ChevronUp} onClick={onClick}>
      {hiddenMessages > 0
        ? t(($) => $.detail.timeline_show_earlier, { count: hiddenMessages })
        : t(($) => $.detail.timeline_show_earlier_activity)}
    </TimelineBar>
  );
}

function TimelineSkeleton() {
  return (
    <div className="flex flex-col gap-3">
      {[0, 1].map((i) => (
        <div key={i} className="flex gap-3 p-4">
          <Skeleton className="h-10 w-10 shrink-0 rounded-full" />
          <div className="flex-1 space-y-2">
            <Skeleton className="h-4 w-32" />
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-4/5" />
          </div>
        </div>
      ))}
    </div>
  );
}

// When the trailing block is expanded, we still truncate its body to the most
// recent N entries — a single block of 50 status flips drowns the comment area
// as badly as N blocks of 1 would. Older entries fold behind a "Show N more
// activities" line that expands in place.
const LAST_ACTIVITY_BLOCK_VISIBLE_LIMIT = 8;

// Collapsible wrapper for an activity block. Older blocks default to a single
// "N activities" summary line so the timeline isn't dominated by status /
// priority / assignee churn; the trailing block stays expanded because it
// usually answers "what just happened?". Expansion state is owned by the
// parent so it survives the block leaving and re-entering the window.
function ActivityBlock({
  entries,
  expanded,
  onToggle,
  truncateOlder,
  showOlder,
  onToggleShowOlder,
  highlightedId,
  getActorName,
  resolveStatusLabel,
  resolveStatusCategory,
  resolveStatusColor,
  t,
  timeAgo,
}: {
  entries: TimelineEntry[];
  expanded: boolean;
  onToggle: () => void;
  // Trailing block only: when true, the body shows only the most recent
  // LAST_ACTIVITY_BLOCK_VISIBLE_LIMIT entries with the older ones folded
  // behind a "Show N more activities" inline toggle.
  truncateOlder: boolean;
  showOlder: boolean;
  onToggleShowOlder: () => void;
  highlightedId: string | null;
  getActorName: (type: string, id: string) => string;
  resolveStatusLabel: (statusKey: string) => string;
  resolveStatusCategory: (statusKey: string) => IssueStatusCategory;
  /** A custom status's own `#rrggbb`; null for built-ins and unknown keys. */
  resolveStatusColor: (statusKey: string) => string | null;
  t: ActivityT;
  timeAgo: (dateStr: string) => string;
}) {
  if (!expanded) {
    const count = entries.length;
    return (
      <div>
        <button
          type="button"
          onClick={onToggle}
          className="flex items-center gap-1.5 text-caption text-muted-foreground transition-colors hover:text-foreground"
        >
          <ChevronRight className="h-3 w-3 shrink-0" />
          <span>{t(($) => $.activity.activity_count, { count })}</span>
        </button>
      </div>
    );
  }
  const hiddenOlderCount =
    truncateOlder && !showOlder && entries.length > LAST_ACTIVITY_BLOCK_VISIBLE_LIMIT
      ? entries.length - LAST_ACTIVITY_BLOCK_VISIBLE_LIMIT
      : 0;
  const visibleEntries =
    hiddenOlderCount > 0 ? entries.slice(-LAST_ACTIVITY_BLOCK_VISIBLE_LIMIT) : entries;
  // Hide the "v N activities" collapse header while we're in the truncated
  // default state. The "Show N more" link is the only control users need
  // when they're glancing at recent activity — stacking two chevron rows
  // looked like nested folds and added visual noise without value. Once the
  // user explicitly reveals older entries, the header reappears so they can
  // fold the whole block back to a single count line.
  const showHeader = hiddenOlderCount === 0;
  return (
    <div className="flex flex-col gap-3">
      {showHeader && (
        <button
          type="button"
          onClick={onToggle}
          className="flex items-center gap-1.5 text-caption text-muted-foreground transition-colors hover:text-foreground"
        >
          <ChevronDown className="h-3 w-3 shrink-0" />
          <span>{t(($) => $.activity.activity_count, { count: entries.length })}</span>
        </button>
      )}
      {hiddenOlderCount > 0 && (
        <button
          type="button"
          onClick={onToggleShowOlder}
          className="flex items-center gap-1.5 text-caption text-muted-foreground transition-colors hover:text-foreground"
        >
          <ChevronRight className="h-3 w-3 shrink-0" />
          <span>{t(($) => $.activity.show_more_activities, { count: hiddenOlderCount })}</span>
        </button>
      )}
      {visibleEntries.map((entry) => {
        const details = (entry.details ?? {}) as Record<string, string>;
        const isStatusChange = entry.action === "status_changed";
        const isPriorityChange = entry.action === "priority_changed";
        const isStartDateChange = entry.action === "start_date_changed";
        const isDueDateChange = entry.action === "due_date_changed";

        let leadIcon: React.ReactNode;
        if (isStatusChange && details.to) {
          leadIcon = (
            <StatusIcon
              status={details.to as IssueStatus}
              category={resolveStatusCategory(details.to ?? "")}
              color={resolveStatusColor(details.to ?? "")}
              className="h-4 w-4 shrink-0"
            />
          );
        } else if (isPriorityChange && details.to) {
          leadIcon = <PriorityIcon priority={details.to as IssuePriority} className="h-4 w-4 shrink-0" />;
        } else if (isStartDateChange) {
          leadIcon = <CalendarClock className="h-4 w-4 shrink-0 text-muted-foreground" />;
        } else if (isDueDateChange) {
          leadIcon = <Calendar className="h-4 w-4 shrink-0 text-muted-foreground" />;
        } else {
          leadIcon = <ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} size="sm" />;
        }

        return (
          <div key={entry.id} id={`activity-${entry.id}`}
            className={cn("flex items-center text-caption text-muted-foreground", highlightedId === entry.id && "bg-accent")}>
            <div className="mr-2 flex w-4 shrink-0 justify-center">
              {leadIcon}
            </div>
            <div className="flex min-w-0 flex-1 items-center gap-1">
              <span className="shrink-0 font-medium">{getActorName(entry.actor_type, entry.actor_id)}</span>
              <span className="truncate">{formatActivity(entry, t, getActorName, resolveStatusLabel)}</span>
              {(entry.coalesced_count ?? 1) > 1 &&
                entry.action !== "task_completed" &&
                entry.action !== "task_failed" && (
                  <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-caption font-medium tabular-nums text-muted-foreground">
                    {t(($) => $.activity.coalesced_badge, { count: entry.coalesced_count ?? 1 })}
                  </span>
                )}
              <Tooltip>
                <TooltipTrigger
                  render={
                    <span className="ml-auto shrink-0 cursor-default">
                      {timeAgo(entry.created_at)}
                    </span>
                  }
                />
                <TooltipContent side="top">
                  {new Date(entry.created_at).toLocaleString()}
                </TooltipContent>
              </Tooltip>
            </div>
          </div>
        );
      })}
    </div>
  );
}

// ---------------------------------------------------------------------------
// SubIssueRow — sub-issue list item with inline status & assignee editing
// ---------------------------------------------------------------------------

const SubIssueRow = memo(function SubIssueRow({
  child,
  childProgress,
  rowProps,
  customProperties,
}: {
  child: Issue;
  /** The sub-issue's OWN children progress (it can itself be a parent). */
  childProgress?: { done: number; total: number };
  /** User-level display preference: which built-in fields the row shows. */
  rowProps: SubIssueRowProperties;
  /** Workspace custom properties the user opted into showing on rows. */
  customProperties: IssueProperty[];
}) {
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const updateIssue = useUpdateIssue();
  const selected = useIssueSelectionStore((s) => s.selectedIds.has(child.id));
  const toggleSelected = useIssueSelectionStore((s) => s.toggle);
  // Category, not key: a custom status in the done/cancelled categories is
  // finished work and has to strike through like any other. (MUL-6243)
  const isDone = issueBehavesAsAny(child, ["done", "cancelled"]);
  const labels = rowProps.labels ? (child.labels ?? []) : [];
  const customPropsWithValue = customProperties.filter(
    (p) => child.properties?.[p.id] !== undefined,
  );

  const handleUpdate = useCallback(
    (updates: Partial<UpdateIssueRequest>) => {
      updateIssue.mutate(
        {
          id: child.id,
          ...updates,
        },
        {
          onError: (err) =>
            toast.error(
              err instanceof Error && err.message
                ? err.message
                : t(($) => $.detail.update_failed),
            ),
        },
      );
    },
    [child.id, updateIssue, t],
  );

  // AppLink wraps only the title/identifier area. Pickers and checkbox are
  // siblings, so their clicks never navigate — no stopPropagation acrobatics
  // and no risk of the native checkbox / picker triggers being blocked.
  // Right-click anywhere on the row opens the shared issue actions menu
  // (priority, labels, dates, delete, …) — the same menu as list rows.
  return (
    <IssueActionsContextMenu issue={child}>
      <div
        className={cn(
          "flex items-center gap-2.5 px-3 py-2 hover:bg-accent/50 transition-colors group/row",
          selected && "bg-accent/30",
        )}
      >
        {/* Priority ⇄ checkbox slot, mirroring the main list rows: the
            priority icon yields to the selection checkbox on hover/focus.
            Opacity (not display) swap keeps the checkbox keyboard-tabbable. */}
        <div className="relative flex h-4 w-4 shrink-0 items-center justify-center">
          {rowProps.priority && (
            <PriorityIcon
              priority={child.priority}
              className={cn(
                "transition-opacity",
                selected
                  ? "opacity-0"
                  : "group-hover/row:opacity-0 group-focus-within/row:opacity-0",
              )}
            />
          )}
          <input
            type="checkbox"
            checked={selected}
            onChange={() => toggleSelected(child.id)}
            aria-label={`Select ${child.identifier}`}
            className={cn(
              "absolute inset-0 cursor-pointer accent-primary transition-opacity",
              selected
                ? "opacity-100"
                : "opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100",
            )}
          />
        </div>
        <StatusPicker
          status={child.status}
          onUpdate={handleUpdate}
          align="start"
          trigger={
            <StatusIcon
              status={child.status}
              className="h-[15px] w-[15px] shrink-0"
            />
          }
        />
        <AppLink
          href={paths.issueDetail(child.id)}
          className="flex min-w-0 flex-1 items-center gap-2.5"
        >
          <span className="text-micro text-muted-foreground tabular-nums font-medium shrink-0">
            {child.identifier}
          </span>
          <IssueAgentActivityIndicator issueId={child.id} />
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            <span
              className={cn(
                "text-body truncate",
                isDone
                  ? "text-muted-foreground"
                  : "group-hover/row:text-foreground",
              )}
            >
              <InlineMathText>{child.title}</InlineMathText>
            </span>
            {labels.length > 0 && (
              <span className="hidden max-w-[200px] shrink-0 items-center gap-1 overflow-hidden md:inline-flex">
                {labels.slice(0, 2).map((label) => (
                  <LabelChip key={label.id} label={label} />
                ))}
                {labels.length > 2 && (
                  <span className="text-micro text-muted-foreground">
                    +{labels.length - 2}
                  </span>
                )}
              </span>
            )}
            {customPropsWithValue.length > 0 && (
              <span className="hidden max-w-[260px] shrink-0 items-center gap-1 overflow-hidden md:inline-flex">
                {customPropsWithValue.slice(0, 3).map((property) => (
                  <span
                    key={property.id}
                    className="inline-flex max-w-[120px] items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5 text-micro text-muted-foreground"
                  >
                    <PropertyIcon property={property} className="size-3 text-micro" />
                    <CustomPropertyValueDisplay
                      property={property}
                      value={child.properties?.[property.id]}
                    />
                  </span>
                ))}
              </span>
            )}
            {rowProps.childProgress && childProgress && childProgress.total > 0 && (
              <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5">
                <ProgressRing
                  done={childProgress.done}
                  total={childProgress.total}
                  size={11}
                />
                <span className="text-micro text-muted-foreground tabular-nums font-medium">
                  {childProgress.done}/{childProgress.total}
                </span>
              </span>
            )}
          </span>
        </AppLink>
        {rowProps.dueDate && child.due_date && (
          <DueDatePicker
            dueDate={child.due_date}
            onUpdate={handleUpdate}
            align="end"
            trigger={
              <span
                className={cn(
                  "flex shrink-0 items-center gap-1 text-caption tabular-nums",
                  !isDone && isPastDateOnly(child.due_date)
                    ? "text-destructive"
                    : "text-muted-foreground",
                )}
              >
                <CalendarDays className="size-3" />
                {shortDate(child.due_date)}
              </span>
            }
          />
        )}
        {rowProps.assignee && (
          <AssigneePicker
            assigneeType={child.assignee_type}
            assigneeId={child.assignee_id}
            onUpdate={handleUpdate}
            align="end"
            trigger={
              child.assignee_type && child.assignee_id ? (
                <ActorAvatar
                  actorType={child.assignee_type}
                  actorId={child.assignee_id}
                  size="sm"
                  className="shrink-0"
                />
              ) : (
                <span
                  aria-hidden
                  className="h-5 w-5 rounded-full border border-dashed border-muted-foreground/30 shrink-0"
                />
              )
            }
          />
        )}
      </div>
    </IssueActionsContextMenu>
  );
});

// ---------------------------------------------------------------------------
// SubIssueDisplayPopover — per-user "which properties do rows show" control
// ---------------------------------------------------------------------------

// Reuses the main Display panel's `card_*` labels — the property names are
// identical, so the sub-issues control needs no locale keys of its own.
const SUB_ISSUE_ROW_PROPERTY_LABEL_KEY: Record<
  SubIssueRowPropertyKey,
  "card_priority" | "card_labels" | "card_child_progress" | "card_due_date" | "card_assignee"
> = {
  priority: "card_priority",
  labels: "card_labels",
  childProgress: "card_child_progress",
  dueDate: "card_due_date",
  assignee: "card_assignee",
};

function SubIssueDisplayPopover({
  workspaceProperties,
}: {
  workspaceProperties: IssueProperty[];
}) {
  const { t } = useT("issues");
  const rowProperties = useSubIssueDisplayStore((s) => s.rowProperties);
  const rowPropertyIds = useSubIssueDisplayStore((s) => s.rowPropertyIds);
  const toggleRowProperty = useSubIssueDisplayStore((s) => s.toggleRowProperty);
  const toggleRowPropertyId = useSubIssueDisplayStore((s) => s.toggleRowPropertyId);

  return (
    <Popover>
      <Tooltip>
        <PopoverTrigger
          render={
            <TooltipTrigger
              render={
                <button
                  type="button"
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                  aria-label={t(($) => $.display.tooltip)}
                >
                  <SlidersHorizontal className="h-3.5 w-3.5" />
                </button>
              }
            />
          }
        />
        <TooltipContent side="bottom">{t(($) => $.display.tooltip)}</TooltipContent>
      </Tooltip>
      <PopoverContent align="end" className="w-56 p-0">
        <div className="px-3 py-2.5">
          <div className="space-y-2">
            {SUB_ISSUE_ROW_PROPERTY_KEYS.map((key) => (
              <label
                key={key}
                className="flex cursor-pointer items-center justify-between"
              >
                <span className="text-body">
                  {t(($) => $.display[SUB_ISSUE_ROW_PROPERTY_LABEL_KEY[key]])}
                </span>
                <Switch
                  size="sm"
                  checked={rowProperties[key]}
                  onCheckedChange={() => toggleRowProperty(key)}
                />
              </label>
            ))}
            {workspaceProperties.map((property) => (
              <label
                key={property.id}
                className="flex cursor-pointer items-center justify-between gap-3"
              >
                <span className="flex min-w-0 items-center gap-1.5 truncate text-body">
                  <PropertyIcon property={property} className="size-3.5 text-caption" />
                  <span className="truncate">{property.name}</span>
                </span>
                <Switch
                  size="sm"
                  checked={rowPropertyIds.includes(property.id)}
                  onCheckedChange={() => toggleRowPropertyId(property.id)}
                />
              </label>
            ))}
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}

// ---------------------------------------------------------------------------
// Props
// ---------------------------------------------------------------------------

/** Lets a newly opened conversation settle before the @ picker's list loads. */
const LIST_LOAD_DELAY_MS = 1500;

interface IssueDetailProps {
  issueId: string;
  onDelete?: () => void;
  /** Called after the issue is marked as done via the toolbar button. */
  onDone?: () => void;
  defaultSidebarOpen?: boolean;
  /** Embed the activity, run history and comment composer in a project panel. */
  activityOnly?: boolean;
  /** Embed the issue as a project chat. Its controls render into `actionsContainer`. */
  researchTarget?: { projectId: string; nodeId: string | null; title?: string; actionsContainer?: HTMLElement | null };
  layoutId?: string;
  /** When set, the issue detail will auto-scroll to this comment and briefly highlight it. */
  highlightCommentId?: string;
  highlightActivityId?: string;
  /**
   * Bump to replay the `highlightCommentId` landing on an already-mounted
   * detail. A remount replays it by itself (fresh mount, cleared memento
   * entry); this token is for the one path with neither remount nor
   * guaranteed re-render — re-clicking the notification row that is already
   * open (see InboxPage.handleSelect). The bump both re-arms the landing
   * guard and forces the render that re-reads the cleared memento entry.
   */
  highlightRequestToken?: number;
  /**
   * Far-left header slot, replacing the mobile sidebar trigger. A host that
   * embeds this detail one level deep (the inbox, on a phone) passes its own
   * "back" control here instead of stacking a second 48px bar above us — the
   * breadcrumb this header already renders names the issue's container, not
   * the surface the reader arrived from, so only the host can spell that trip.
   */
  leadingAction?: ReactNode;
}

// ---------------------------------------------------------------------------
// Not found
// ---------------------------------------------------------------------------

/**
 * Exported so `IssueDetailRoute` can render it for an identifier that names no
 * issue. The route must NOT fall through to `IssueDetail` in that case: doing
 * so mounts a second observer on the already-failed query, which refetches it
 * and restarts the resolve/remount cycle indefinitely.
 */
export function IssueNotFound({
  showBackLink = true,
  leading,
}: {
  showBackLink?: boolean;
  /**
   * Host-supplied way back, mirrored from `IssueDetailProps.leadingAction`. A
   * host that hands its whole screen to this component (the inbox, on a phone)
   * has no bar of its own left, so this state has to carry the trip back or
   * there is none.
   */
  leading?: ReactNode;
}) {
  const { t } = useT("issues");
  const backOrReplace = useBackOrReplace();
  const paths = useWorkspacePaths();

  return (
    <div className="flex flex-1 min-h-0 flex-col">
      {leading && (
        <div className={cn("flex h-12 shrink-0 items-center gap-2 border-b", PAGE_GUTTER)}>{leading}</div>
      )}
      <div className="flex flex-1 min-h-0 flex-col items-center justify-center gap-3 text-body text-muted-foreground">
        <p>{t(($) => $.detail.not_found)}</p>
        {showBackLink && (
          <Button variant="outline" size="sm" onClick={() => backOrReplace(paths.issues())}>
            <ChevronLeft className="mr-1 h-3.5 w-3.5" />
            {t(($) => $.detail.back)}
          </Button>
        )}
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Loading skeleton
// ---------------------------------------------------------------------------

/**
 * Exported so `IssueDetailRoute` can show the identical frame while it resolves
 * an identifier URL to its issue — the two waits are indistinguishable to the
 * user, and rendering the same skeleton keeps them that way.
 */
export function IssueDetailSkeleton({ leading }: { leading?: ReactNode } = {}) {
  return (
    <div className="flex flex-1 min-h-0 flex-col">
      {/* The way back is real from the first frame, not once the issue lands:
          a host that gave up its own bar for `leadingAction` has nothing else
          to offer while this skeleton owns the screen. */}
      <div className={cn("flex h-12 shrink-0 items-center gap-2 border-b", PAGE_GUTTER)}>
        {leading ?? (
          <>
            <Skeleton className="h-4 w-16" />
            <Skeleton className="h-4 w-4" />
            <Skeleton className="h-4 w-24" />
          </>
        )}
      </div>
      <div className="flex flex-1 min-h-0">
        {/* Same scrollbar-gutter as the loaded scroller below, so the skeleton
            column doesn't shift sideways when real content mounts. */}
        <div className="flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]">
          <div className={cn(CONVERSATION_COLUMN, "py-4")}>
            <TimelineSkeleton />
          </div>
        </div>
        <div className="hidden md:block w-[380px] border-l p-4 space-y-5">
          {Array.from({ length: 4 }).map((_, i) => (
            <div key={i} className="flex items-center gap-2">
              <Skeleton className="h-3 w-16 shrink-0" />
              <Skeleton className="h-5 w-24" />
            </div>
          ))}
          <Skeleton className="h-px w-full" />
          {Array.from({ length: 3 }).map((_, i) => (
            <div key={i} className="flex items-center gap-2">
              <Skeleton className="h-3 w-16 shrink-0" />
              <Skeleton className="h-4 w-28" />
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

/** Gutters of the conversation and the composer, shared so their edges line up. */
const CONVERSATION_COLUMN = "mx-auto w-full max-w-4xl px-3 md:px-8 @max-sm/manager:px-3";

// ---------------------------------------------------------------------------
// IssueDetail
// ---------------------------------------------------------------------------

export function IssueDetail({ issueId, onDelete, onDone, defaultSidebarOpen = true, activityOnly = false, researchTarget, layoutId = "multica_issue_detail_layout", highlightCommentId, highlightActivityId, highlightRequestToken, leadingAction }: IssueDetailProps) {
  const highlightTargetId = highlightActivityId ?? highlightCommentId;
  const { t } = useT("issues");
  const { t: projects } = useT("projects");
  const timeAgo = useTimeAgo();
  const id = issueId;
  const user = useAuthStore((s) => s.user);
  const paths = useWorkspacePaths();
  const openModal = useModalStore((state) => state.open);

  // Issue navigation — read from TQ list cache
  const wsId = useWorkspaceId();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  // Workspace owners and admins moderate any comment authored by anyone
  // (mirrors backend `comment.go:507-512`). Computed here so per-comment
  // rendering doesn't have to re-derive it for every row.
  const currentUserRole =
    members.find((m) => m.user_id === user?.id)?.role ?? null;
  const canModerateComments =
    currentUserRole === "owner" || currentUserRole === "admin";
  // The editors' @ picker offers issues from this list. Nothing on the page
  // waits for it, so it loads once the conversation is up.
  const [listWanted, setListWanted] = useState(false);
  const { data: allIssues = [] } = useQuery({ ...issueListOptions(wsId), enabled: listWanted });
  const { getActorName } = useActorName();
  const resolveStatusLabel = useStatusLabel(wsId);
  // The glyph set is per CATEGORY (MUL-6243), so a status-change entry for a
  // custom status drew the same icon as the built-in it sits beside — an
  // "In Review → Awaiting Response" line looked like nothing had moved. Colour
  // is what carries a custom status's own identity, as the inbox row and the
  // status-changed detail label already render it. `colorOf` is what keeps a
  // built-in on its semantic token instead of the catalog's seed hex.
  const { categoryOf: resolveStatusCategory, colorOf: resolveStatusColor } =
    useIssueStatuses(wsId);
  // Description autosave is deliberately NOT gated (no explicit submit; the
  // editor already strips `blob:` before serializing and binds ids on the
  // later save). It still needs the failure toast, or a failed upload just
  // erases its own placeholder and the file disappears unexplained.
  const { uploadWithToast } = useEditorUpload();
  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: layoutId,
  });
  const sidebarRef = usePanelRef();
  const compact = useIsMobile();
  const [pane, setPane] = useState<HTMLDivElement | null>(null);
  const [narrow, setNarrow] = useState(false);
  const detailsId = useId();
  const focusDetails = useRef(false);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const [pickerIssue, setPickerIssue] = useState<string>();
  useLayoutEffect(() => {
    if (!pane) return;
    const measure = () => {
      const width = pane.clientWidth;
      if (width) setNarrow(width < 900);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(pane);
    return () => observer.disconnect();
  }, [pane]);
  const isMobile = compact || narrow || !!researchTarget;
  const desktopSidebarInitialOpen = getAnimatedRightSidebarInitialOpen(
    defaultSidebarOpen,
    defaultLayout,
  );
  const {
    open: desktopSidebarOpen,
    visualOpen: desktopSidebarVisualOpen,
    motionEnabled: desktopSidebarMotionEnabled,
    beginToggle: beginDesktopSidebarToggle,
    handleResize: handleDesktopSidebarResize,
  } = useAnimatedRightSidebarState(desktopSidebarInitialOpen);
  // A hidden panel can report zero when the group shrinks below its minimum.
  // Keep the reader's desktop width (including a deliberate collapse) across rotation.
  const desktopWidth = useRef<number | null>(null);
  const wasCompact = useRef(isMobile);
  useLayoutEffect(() => {
    const restore = wasCompact.current && !isMobile;
    wasCompact.current = isMobile;
    if (restore && desktopWidth.current !== null) {
      sidebarRef.current?.resize(desktopWidth.current);
    }
  }, [isMobile, sidebarRef]);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);

  useEffect(() => {
    setMobileSidebarOpen(false);
  }, [isMobile, id]);
  const sidebarOpen = isMobile ? mobileSidebarOpen : desktopSidebarOpen;
  const [propertiesOpen, setPropertiesOpen] = useState(true);
  const [detailsOpen, setDetailsOpen] = useState(true);
  const [descriptionOpen, setDescriptionOpen] = useState(true);
  const [parentIssueOpen, setParentIssueOpen] = useState(true);
  const [pullRequestsOpen, setPullRequestsOpen] = useState(true);
  const [metadataOpen, setMetadataOpen] = useState(false);
  const githubSettings = useGitHubSettings();

  // Per-issue, per-session set of optional properties currently visible in
  // the sidebar Properties section. Seeded on issue switch with whichever
  // fields are already set; "+ Add property" adds an entry, clearing a
  // value does *not* remove one (avoids row-flicker on edit → clear).
  // Resets when the user navigates to a different issue.
  const [visibleOptionalProps, setVisibleOptionalProps] = useState<Set<OptionalPropKey>>(
    () => new Set(),
  );
  // Same progressive-disclosure machinery for custom properties, keyed by
  // property definition id instead of a static key union.
  const [visibleCustomProps, setVisibleCustomProps] = useState<Set<string>>(() => new Set());
  const [autoOpenCustomProp, setAutoOpenCustomProp] = useState<string | null>(null);
  // Optional property to auto-open as soon as it's mounted (the user just
  // picked it from "+ Add property" and we want them dropped straight into
  // edit state). Consumed by the row that matches this key, cleared after.
  const [autoOpenProp, setAutoOpenProp] = useState<OptionalPropKey | null>(null);
  // Controlled state for the "+ Add property" popover. Base UI's Popover
  // doesn't auto-dismiss on item click (it's not a Menu primitive), so the
  // popover would stay open behind the newly auto-opened picker — two
  // popovers stacked. We close it explicitly in `addOptionalProp`.
  const [addPropPopoverOpen, setAddPropPopoverOpen] = useState(false);
  const commentInputRef = useRef<CommentInputHandle>(null);
  const startReply = useCallback<CommentInputHandle["replyTo"]>((target) => {
    commentInputRef.current?.replyTo(target);
  }, []);
  // State, not a plain ref: the scroll and find hooks have to re-run when the
  // element appears after the loading skeleton.
  const [scrollContainerEl, setScrollContainerEl] = useState<HTMLDivElement | null>(null);
  // Pull-based scroll restoration (MUL-4741): the platform serves the offset
  // captured when this route was last left.
  //
  // The container key carries the issue id: on the issue route that is
  // redundant with the route scoping, but in the inbox the selection lives
  // in the query string while memento entries key by pathname — a bare
  // "main" would restore notification A's offset into notification B's
  // detail.
  const scrollContainerKey = `main:${id}`;
  const restoredScrollTop = useRestoredScrollOffset(scrollContainerKey);
  const restoreScrollRef = useRestoredScrollRef(scrollContainerKey);
  // Whether this issue's comment-highlight deep link already landed here
  // (survives the tab's unmount, unlike didHighlightRef below): a remount
  // that restores the view must not re-run the jump.
  //
  // The landing effect reads it through a ref, NOT through its dependency
  // array: recording the landing writes this very value, and as an effect
  // dependency that write would re-fire the effect one commit after the
  // jump — whose cleanup cancels the centering rAF loop and the highlight
  // fade before a single frame ran. Every path that must re-evaluate the
  // landing already re-runs the effect through another dependency (mount,
  // items arriving, token bump), and the render that precedes it refreshes
  // this ref.
  const consumedHighlightId = useRestoredViewState(issueHighlightMementoKey(id));
  const consumedHighlightRef = useRef(consumedHighlightId);
  consumedHighlightRef.current = consumedHighlightId;
  const writeViewState = useViewStateWriter();
  const rightSidebarShortcutTargetRef = useRef<HTMLDivElement | null>(null);
  const attachScrollContainer = useCallback(
    (el: HTMLDivElement | null) => {
      rightSidebarShortcutTargetRef.current = el;
      setScrollContainerEl(el);
      restoreScrollRef(el);
    },
    [restoreScrollRef],
  );
  const [highlightedId, setHighlightedId] = useState<string | null>(null);
  // Per-session: which resolved threads the user has temporarily expanded.
  // Not persisted (matches Linear) — reload collapses everything back to bars.
  // Store-backed (not component state) so the command palette's fold/unfold
  // all-comments commands can drive it from outside this page.
  const expandedResolved = useResolvedExpandStore(selectExpandedResolved(id));
  const setResolvedExpanded = useResolvedExpandStore((s) => s.setExpanded);
  const toggleResolvedExpand = useCallback((commentId: string, expand: boolean) => {
    setResolvedExpanded(id, commentId, expand);
    // On collapse the thread shrinks and the viewport would jump to whatever was
    // below; pull the just-folded thread back into view with the smallest
    // movement. rAF waits for the collapse to land before measuring.
    if (!expand) {
      requestAnimationFrame(() =>
        document.getElementById(`comment-${commentId}`)?.scrollIntoView({ block: "nearest" }),
      );
    }
  }, [id, setResolvedExpanded]);
  const collapseThread = useCallback(
    (rootId: string) => toggleResolvedExpand(rootId, false),
    [toggleResolvedExpand],
  );
  const clearResolvedExpand = useCallback((commentId: string) => {
    setResolvedExpanded(id, commentId, false);
  }, [id, setResolvedExpanded]);

  // Per-session activity-block expansion overrides. The default rule is
  // "only the trailing block is expanded" (computed from the conversation
  // below); these two sets capture user clicks that diverge from the default.
  // Two sets are needed because "default" can flip when a new activity block
  // appends — without an explicit collapse override, a manually-collapsed
  // older block would re-expand when it stops being the trailing one (or vice
  // versa). Not persisted, matches the resolved-thread behaviour above.
  const [expandedActivityIds, setExpandedActivityIds] = useState<Set<string>>(() => new Set());
  const [collapsedActivityIds, setCollapsedActivityIds] = useState<Set<string>>(() => new Set());
  // Block IDs where the user has explicitly chosen to also reveal the older
  // (pre-last-8) entries within the trailing block. Kept independent of the
  // expanded/collapsed sets so collapsing then re-expanding preserves the
  // "show all" choice, and so the choice survives the block losing its
  // trailing position when a new comment lands after it.
  const [showOlderActivityIds, setShowOlderActivityIds] = useState<Set<string>>(() => new Set());
  const toggleActivityBlock = useCallback((id: string, currentlyExpanded: boolean) => {
    if (currentlyExpanded) {
      setCollapsedActivityIds((prev) => {
        const next = new Set(prev);
        next.add(id);
        return next;
      });
      setExpandedActivityIds((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    } else {
      setExpandedActivityIds((prev) => {
        const next = new Set(prev);
        next.add(id);
        return next;
      });
      setCollapsedActivityIds((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  }, []);
  const showOlderActivities = useCallback((id: string) => {
    setShowOlderActivityIds((prev) => {
      if (prev.has(id)) return prev;
      const next = new Set(prev);
      next.add(id);
      return next;
    });
  }, []);
  const didHighlightRef = useRef<string | null>(null);
  // The landing in progress: its re-centering frame and highlight timer.
  const landingRef = useRef({ frame: 0, fade: 0 });
  useEffect(() => {
    const landing = landingRef.current;
    return () => {
      cancelAnimationFrame(landing.frame);
      window.clearTimeout(landing.fade);
    };
  }, []);
  // Last seen highlightRequestToken; a bump re-arms didHighlightRef so the
  // landing effect below replays on an already-mounted detail.
  const lastHighlightRequestTokenRef = useRef(highlightRequestToken);

  // Issue data from TQ — uses detail query, seeded from list cache if available.
  // Only seed when description is present; the list API omits it, so a partial
  // list row must not masquerade as a hydrated issue detail.
  const { data: issue = null, isLoading: issueLoading, refetch: refetchIssue } = useQuery({
    ...issueDetailOptions(wsId, id),
    // List rows and issue-created realtime payloads intentionally omit the
    // detail-only source-context snapshot. They can still seed this query via
    // initialData, so always reconcile with the authoritative detail endpoint
    // when the detail view mounts. Without this, the global Infinity staleTime
    // hides source context until a full page refresh.
    refetchOnMount: "always",
    initialData: () => {
      const cached = allIssues.find((i) => i.id === id);
      return cached?.description != null ? cached : undefined;
    },
  });
  const openCommentSubIssue = useCallback((commentId: string) => {
    if (!issue) return;
    openModal("quick-create-issue", {
      anchor_comment_id: commentId,
      parent_issue_id: issue.id,
      parent_issue_identifier: issue.identifier,
      ...(issue.project_id ? { project_id: issue.project_id } : {}),
      ...(issue.assignee_type && issue.assignee_id
        ? { assignee_type: issue.assignee_type, assignee_id: issue.assignee_id }
        : {}),
    });
  }, [issue, openModal]);

  // Record recent visit
  const recordVisit = useRecentIssuesStore((s) => s.recordVisit);
  const recordRecentContext = useRecentContextStore((s) => s.recordVisit);
  useEffect(() => {
    if (issue) {
      recordVisit(wsId, issue.id);
      recordRecentContext(wsId, {
        type: "issue",
        id: issue.id,
        label: issue.identifier,
        subtitle: issue.title,
        status: issue.status,
      });
    }
  }, [issue?.id, wsId]); // eslint-disable-line react-hooks/exhaustive-deps

  // Fire `onDelete` once when the issue transitions from loaded to missing.
  // Delete goes through a shell-level modal, so the caller (e.g. inbox) can't
  // be notified directly — instead, the detail page observes its own cache
  // clearing and runs the callback. We navigate via `onDeletedFallbackPath` on
  // the actions menu when no callback is supplied (standalone routes).
  const hadIssueRef = useRef(false);
  const firedDeleteCallbackRef = useRef(false);
  useEffect(() => {
    if (issue) {
      hadIssueRef.current = true;
      firedDeleteCallbackRef.current = false;
      return;
    }
    if (
      hadIssueRef.current &&
      !issueLoading &&
      !firedDeleteCallbackRef.current &&
      onDelete
    ) {
      firedDeleteCallbackRef.current = true;
      onDelete();
    }
  }, [issue, issueLoading, onDelete]);

  // Custom hooks — encapsulate timeline, reactions, subscribers
  // Project segment in the breadcrumb. The issue's project_id is the source of
  // truth — same URL renders the same breadcrumb regardless of entry path.
  const issueProjectId = issue?.project_id;
  const fileDock = useFileDock(wsId, !researchTarget && user && issue?.workspace_id === wsId ? { kind: "issue", id: issue.id } : null, issueProjectId, issue?.identifier);
  const { data: breadcrumbProject = null, isPending: projectPending, isError: projectError } = useQuery({
    ...projectDetailOptions(wsId, issueProjectId ?? ""),
    enabled: !!issueProjectId,
  });
  const currentResearchProject = !projectError && !!issue && issue.id === id && issue.workspace_id === wsId &&
    breadcrumbProject?.mode === "research" && breadcrumbProject.workspace_id === wsId &&
    issue.project_id === breadcrumbProject.id;
  const managerChat = currentResearchProject && breadcrumbProject.manager_issue_id === id;
  const researchProjectId = !activityOnly && currentResearchProject ? breadcrumbProject.id : null;
  const {
    data: researchTree, isPending: treePending, isError: treeError,
  } = useQuery({
    ...projectTreeOptions(wsId, researchProjectId ?? ""),
    enabled: !!researchProjectId,
  });
  useProjectTreeScope(wsId, researchTarget ? "" : researchProjectId ?? "");

  // issue_activity can describe work inherited from an ancestor. Only the
  // current, directly linked node supplies the history and steer target.
  const directNode = managerChat || treeError ? undefined : researchTree?.nodes.find((node) =>
    node.issue_id === id && node.workspace_id === wsId && node.project_id === researchProjectId);
  const targetMatches = !researchTarget || (
    researchTarget.projectId === researchProjectId &&
    researchTarget.nodeId === (directNode?.id ?? null)
  );
  const awaitingTarget = (!!issueProjectId && projectPending) ||
    (!!researchProjectId && !managerChat && treePending);
  const researchScope: ResearchHistoryScope | null =
    researchProjectId && targetMatches && (managerChat || directNode)
      ? { workspaceId: wsId, projectId: researchProjectId, nodeId: directNode?.id ?? null, issueId: id }
      : null;
  const progressProject = !projectError && breadcrumbProject?.mode === "development" &&
    breadcrumbProject.workspace_id === wsId && issue?.workspace_id === wsId &&
    issue.id === id && issue.project_id === breadcrumbProject.id ? breadcrumbProject.id : undefined;
  const milestoneProject = progressProject ?? (directNode?.parent_node_id ? researchScope?.projectId : undefined);
  const { mutateAsync: publishMilestone } = usePublishIssueProgressMilestone(wsId, {
    projectId: milestoneProject ?? "", issueId: id, nodeId: researchScope?.nodeId ?? undefined,
  });
  const researchHistory = useResearchHistory(researchScope);
  const researchRows = researchScope ? researchHistory.rows : undefined;
  const issueHistoryPage = researchHistory.issue.history.data;
  const isResearchChat = !!researchScope;
  const researchTimeline = useMemo(() => isResearchChat
    ? (issueHistoryPage?.rows ?? []).flatMap((row) => row.source === "issue" ? [row.entry] : [])
    : undefined, [issueHistoryPage, isResearchChat]);
  const {
    timeline, loading: issueTimelineLoading,
    submitComment, submitReply, loadPrevious: loadIssuePrevious, previousStatus: issuePreviousStatus,
    hasPrevious: issueHasPrevious, firstCommentId,
    editComment, deleteComment, toggleResolveComment, toggleReaction: handleToggleReaction,
  } = useIssueTimeline(id, user?.id, researchTimeline, !!issue && !awaitingTarget);
  const timelineLoading = awaitingTarget || (researchScope
    ? researchHistory.research.history.isPending || researchHistory.issue.history.isPending
    : issueTimelineLoading);
  const conversationUp = !!issue && !timelineLoading;
  useEffect(() => {
    if (!conversationUp) return;
    const timer = setTimeout(() => setListWanted(true), LIST_LOAD_DELAY_MS);
    return () => clearTimeout(timer);
  }, [conversationUp]);
  const hasPrevious = researchScope ? researchHistory.hasPrevious : issueHasPrevious;
  const { loadResearch, loadIssue } = researchHistory;
  const researchPagination = [
    loadResearch && researchHistory.research.previousStatus,
    loadIssue && researchHistory.issue.previousStatus,
  ];
  const previousStatus = researchScope
    ? researchPagination.includes("loading") ? "loading" : researchPagination.includes("error") ? "error" : "idle"
    : issuePreviousStatus;
  const loadPrevious = researchScope ? researchHistory.loadPrevious : loadIssuePrevious;
  const timelineFirstCommentId = researchScope ? null : firstCommentId;

  // Resolve / unresolve must always clear the per-session expand entry so
  // re-resolving an already-expanded thread folds it back to the bar (the
  // expand Set is keyed only on commentId, not on resolution state). Without
  // this wrapper, an expand → unresolve → resolve sequence keeps the thread
  // visually expanded after the second resolve.
  const handleResolveToggle = useCallback(
    (commentId: string, resolved: boolean) => {
      // Fold the thread back on any resolve change: clear the thread ROOT's
      // expand entry (expand state is keyed on root id, but a resolve target
      // can be a reply). Walk parent_id up to the root.
      const byId = new Map(timeline.map((e) => [e.id, e]));
      let cur = byId.get(commentId);
      while (cur?.parent_id && byId.get(cur.parent_id)) cur = byId.get(cur.parent_id)!;
      clearResolvedExpand(cur?.id ?? commentId);
      toggleResolveComment(commentId, resolved);
    },
    [timeline, clearResolvedExpand, toggleResolveComment],
  );

  // One chronological conversation: see issue-conversation.ts for how replies,
  // resolved threads and activity map to rows.
  const conversation = useMemo(
    () => buildIssueConversation(timeline, {
      firstCommentId: timelineFirstCommentId, expanded: expandedResolved, researchRows, activityTargetId: highlightActivityId,
    }),
    [timeline, timelineFirstCommentId, expandedResolved, researchRows, highlightActivityId],
  );
  const { items, threads, foldedIn } = conversation;

  // In-page find (Cmd/Ctrl+F). `items.length` is the content signal that
  // triggers a match recompute when comments are added/removed; text edits
  // are caught by the hook's own MutationObserver. Opening find renders the
  // whole loaded conversation below so every message is in the DOM to match.
  const find = useInPageFind({
    container: scrollContainerEl,
    contentKey: items.length,
    enabled: !!issue,
  });
  // Close the bar (and drop highlights) when navigating to another issue —
  // the web route reuses this component instead of remounting.
  const closeFind = find.closeFind;
  useEffect(() => {
    closeFind();
  }, [id, closeFind]);

  // ID of the trailing activity block — the only one expanded by default.
  const lastActivityGroupId = useMemo(
    () => items.findLast((item) => item.kind === "activity-group")?.id ?? null,
    [items],
  );

  // A message the reader asked for, by thread navigator or by following a
  // quote. It may sit behind the window, in a fold or in unloaded history.
  const [pendingJumpId, setPendingJumpId] = useState<string | null>(null);
  const indexOf = useCallback(
    (commentId: string | null | undefined) =>
      commentId ? items.findIndex((item) => item.id === commentId) : -1,
    [items],
  );
  const highlightIdx = highlightActivityId
    ? items.findIndex((item) => item.kind === "activity-group" && item.entries.some((entry) => entry.id === highlightActivityId))
    : indexOf(highlightCommentId);

  // Lazy window over a long timeline (DEMO1-1388): only items from
  // `renderStart` on are rendered; older ones sit behind "Show earlier". The
  // window is anchored by item id in a store, so it neither slides under the
  // reader as comments arrive nor resets when the view remounts. Find and a
  // deep link widen it so their target is in the DOM.
  const windowAnchor = useTimelineWindowStore(selectTimelineWindowAnchor(id));
  const setWindowAnchor = useTimelineWindowStore((s) => s.setAnchor);
  const windowStart = useMemo(
    () => timelineWindowStart(items, windowAnchor),
    [items, windowAnchor],
  );
  useEffect(() => {
    // Pin the default newest window by id the first time it applies.
    if (!isResearchChat && windowAnchor === undefined && windowStart > 0) {
      setWindowAnchor(id, items[windowStart]!.id);
    }
  }, [windowAnchor, windowStart, items, id, setWindowAnchor, isResearchChat]);
  const renderStart = effectiveWindowStart(windowStart, {
    findOpen: find.open || isResearchChat,
    targetIndex: highlightIdx,
  });
  const renderedItems = useMemo(
    () => (renderStart === 0 ? items : items.slice(renderStart)),
    [items, renderStart],
  );
  const hiddenMessageCount = useMemo(
    () => items.slice(0, renderStart).filter((item) => item.kind !== "activity-group").length,
    [items, renderStart],
  );

  // One entry per comment thread that has a row on the page. Feeds both thread
  // navigators, the right-edge rail and the header panel, so they can never
  // disagree about what the threads are or what order they are in.
  const minimapThreads = useMemo<ThreadNavThread[]>(() => {
    const currentUserId = user?.id ?? "";
    return threads.map(({ root, replies, resolved, itemId }) => ({
      id: itemId,
      entry: root,
      resolved,
      replyCount: replies.length,
      // "@me" means the thread concerns this reader: they started it, answered
      // in it, or were @mentioned anywhere in it. Authorship counts because a
      // thread you spoke in is one you are expected to follow.
      involvesMe:
        currentUserId !== "" &&
        [root, ...replies].some(
          (entry) =>
            (entry.actor_type === "member" && entry.actor_id === currentUserId) ||
            mentionsUser(entry.content, currentUserId),
        ),
    }));
  }, [threads, user?.id]);

  const { atEnd, scrollToEnd, release } = useConversationScroll({
    restoreKey: `${wsId}:${id}`,
    scrollContainerEl,
    ready: !!issue && !timelineLoading,
    // Once the deep link has landed (a tab switch back), restoring wins.
    disabled: !!highlightTargetId && consumedHighlightId !== highlightTargetId,
    overrideTop: restoredScrollTop,
  });

  const jumpFlashTimerRef = useRef<number | null>(null);
  useEffect(
    () => () => {
      if (jumpFlashTimerRef.current !== null) window.clearTimeout(jumpFlashTimerRef.current);
    },
    [],
  );
  useEffect(() => setPendingJumpId(null), [id]);
  // Runs again as each step lands: load the page, unfold, widen, then scroll.
  useEffect(() => {
    if (!pendingJumpId || !scrollContainerEl) return;
    const index = indexOf(pendingJumpId);
    if (index < 0) {
      const foldRoot = foldedIn.get(pendingJumpId);
      if (foldRoot) toggleResolvedExpand(foldRoot, true);
      else if (!hasPrevious) setPendingJumpId(null);
      return;
    }
    release();
    if (index < renderStart) {
      setWindowAnchor(id, pendingJumpId);
      return;
    }
    const target = document.getElementById(`comment-${pendingJumpId}`);
    if (!target) return;
    // Drive the container directly, never native scrollIntoView, which also
    // scrolls the desktop shell (#3929).
    scrollContainerEl.scrollTop = Math.max(
      0,
      scrollContainerEl.scrollTop +
        (target.getBoundingClientRect().top - scrollContainerEl.getBoundingClientRect().top) - 16,
    );
    // Flash the landed message so the eye has an anchor after the jump.
    setHighlightedId(pendingJumpId);
    if (jumpFlashTimerRef.current !== null) window.clearTimeout(jumpFlashTimerRef.current);
    jumpFlashTimerRef.current = window.setTimeout(() => setHighlightedId(null), 2000);
    setPendingJumpId(null);
  }, [pendingJumpId, scrollContainerEl, indexOf, foldedIn, hasPrevious, renderStart, id, setWindowAnchor, toggleResolvedExpand, release]);

  // Older messages appear above what is on screen. Remember where the first row
  // is, and put it back once they have rendered, so reading continues backwards.
  const heldRowRef = useRef<{ id: string; top: number } | null>(null);
  const findRow = useCallback(
    (itemId: string) =>
      scrollContainerEl?.querySelector(`[data-conversation-row="${CSS.escape(itemId)}"]`),
    [scrollContainerEl],
  );
  const holdFirstRow = useCallback(() => {
    const first = renderedItems[0];
    const row = first && findRow(first.id);
    heldRowRef.current = row ? { id: first.id, top: row.getBoundingClientRect().top } : null;
    release();
  }, [renderedItems, findRow, release]);
  useLayoutEffect(() => {
    const held = heldRowRef.current;
    if (!held || renderedItems[0]?.id === held.id) return;
    heldRowRef.current = null;
    if (!scrollContainerEl) return;
    let frame = 0;
    let frames = 0;
    // Markdown above keeps settling for a few frames.
    const align = () => {
      const row = findRow(held.id);
      if (!row) return;
      scrollContainerEl.scrollTop += row.getBoundingClientRect().top - held.top;
      if (++frames < 10) frame = requestAnimationFrame(align);
    };
    align();
    return () => cancelAnimationFrame(frame);
  }, [renderedItems, scrollContainerEl, findRow]);

  const showEarlier = useCallback(() => {
    holdFirstRow();
    setWindowAnchor(id, items[earlierWindowStart(renderStart)]!.id);
  }, [holdFirstRow, renderStart, items, id, setWindowAnchor]);

  // Older pages stay on the server until asked for. The control appears once
  // everything already loaded has been revealed.
  const canLoadPrevious = hasPrevious && renderStart === 0;
  const [pendingReveal, setPendingReveal] = useState<{ issueId: string; entries: number } | null>(null);
  const revealPrevious = useCallback(async () => {
    holdFirstRow();
    if (isResearchChat) {
      await loadPrevious();
      return;
    }
    // A full page can cross the lazy window threshold before the reveal
    // effect runs. Keep the held row mounted through that intermediate render.
    if (items[0]) setWindowAnchor(id, items[0].id);
    const before = { issueId: id, entries: timeline.length };
    if ((await loadPrevious()) > 0) setPendingReveal(before);
    else heldRowRef.current = null;
  }, [holdFirstRow, id, items, setWindowAnchor, timeline.length, loadPrevious, isResearchChat]);
  useEffect(() => {
    if (!pendingReveal) return;
    if (pendingReveal.issueId !== id) {
      setPendingReveal(null);
      return;
    }
    // Wait for the render that carries the new page, then keep it unfolded.
    if (timeline.length <= pendingReveal.entries || items.length === 0) return;
    setPendingReveal(null);
    setWindowAnchor(id, items[0]!.id);
  }, [pendingReveal, id, timeline.length, items, setWindowAnchor]);

  // A deep link or a jump to unloaded history, and in-page find, need that
  // history. An error stops the walk and leaves the retry control on screen.
  const isMissing = (commentId: string | null | undefined) =>
    !!commentId && indexOf(commentId) < 0 && !foldedIn.has(commentId);
  const needsHistory = find.open || (highlightActivityId ? highlightIdx < 0 : isMissing(highlightCommentId)) || isMissing(pendingJumpId);
  useEffect(() => {
    if (needsHistory && hasPrevious && previousStatus === "idle") void loadPrevious();
  }, [needsHistory, hasPrevious, previousStatus, timeline, loadPrevious]);

  // Header thread navigator. `open` and `pinned` live here rather than inside
  // the panel because the global shortcut has to be able to open it already
  // pinned, and because the rail needs `threadNavHoverId` to light the tick
  // the panel's pointer is resting on — the two navigators share one
  // coordinate system (MUL-5755).
  const [threadNavOpen, setThreadNavOpen] = useState(false);
  const [threadNavPinned, setThreadNavPinned] = useState(false);
  const [threadNavHoverId, setThreadNavHoverId] = useState<string | null>(null);
  const handleThreadNavOpenChange = useCallback((open: boolean, pinned: boolean) => {
    setThreadNavOpen(open);
    setThreadNavPinned(pinned);
    if (!open) setThreadNavHoverId(null);
  }, []);

  // Global Mod+Shift+O. Scoped to the mounted issue detail and gated on
  // visibility the same way Cmd+F is, so on desktop only the visible tab
  // intercepts the key.
  useEffect(() => {
    if (minimapThreads.length === 0) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.repeat || isImeComposing(e)) return;
      if (!shortcutMatchesEvent(getShortcut("openThreadNav"), e)) return;
      if (!scrollContainerEl || scrollContainerEl.getClientRects().length === 0) return;
      e.preventDefault();
      // The shortcut is a deliberate act, so it opens the pinned state
      // directly. Pressing it again over a hover preview pins that preview
      // rather than closing it, matching what pressing the button does.
      if (threadNavOpen && threadNavPinned) {
        handleThreadNavOpenChange(false, false);
      } else {
        handleThreadNavOpenChange(true, true);
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [
    handleThreadNavOpenChange,
    minimapThreads.length,
    scrollContainerEl,
    threadNavOpen,
    threadNavPinned,
  ]);

  const {
    reactions: issueReactions,
    toggleReaction: handleToggleIssueReaction,
  } = useIssueReactions(id, user?.id);

  const {
    subscribers, isSubscribed, subscriptionReason, subscriptionKnown,
    togglePending, subtreePending,
    toggleSubscribe: handleToggleSubscribe, toggleSubscriber,
    unsubscribeFromSubtree: handleUnsubscribeSubtree,
  } = useIssueSubscribers(id, user?.id);

  // Attachments uploaded against this issue. Drives the description
  // editor's click-time fresh-sign download: NodeViews match
  // `src`/`href` against this list to resolve an attachment id before
  // calling `/api/attachments/{id}`.
  const { data: issueAttachments } = useQuery(issueAttachmentsOptions(id));

  // Sub-issue queries
  const parentIssueId = issue?.parent_issue_id;
  const { data: parentIssue = null } = useQuery({
    ...issueDetailOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
    initialData: () => allIssues.find((i) => i.id === parentIssueId),
  });

  const {
    data: childIssues = [],
    isSuccess: childIssuesLoaded,
    isFetching: childIssuesFetching,
  } = useQuery({
    ...childIssuesOptions(wsId, id),
    enabled: !!issue,
  });
  // Whether this issue has sub-issues, as opposed to "we have not looked yet".
  // childIssuesOptions sets refetchOnMount: "always", so a cached snapshot is
  // re-fetched on every mount and isSuccess alone still describes the previous
  // visit. The unsubscribe control below picks a different server write from
  // this answer, so a defaulted or stale empty array must not count as "no
  // sub-issues" (MUL-5714).
  const childCountKnown = childIssuesLoaded && !childIssuesFetching;
  // Parent's children — used to render the "x/y" progress next to the
  // "Sub-issue of …" breadcrumb under the title.
  const { data: parentChildIssues = [] } = useQuery({
    ...childIssuesOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
  });
  // Workspace-wide parent→(done/total) map; lets each sub-issue row show its
  // OWN nested progress ring without opening it. Same query the list
  // surfaces use, so it's usually already cached.
  const { data: subIssueProgress } = useQuery({
    ...childIssueProgressOptions(wsId),
    enabled: childIssues.length > 0,
  });
  // User-level display preference for sub-issue rows (built-in field toggles
  // + opted-in workspace custom properties). `subIssueCustomProps` resolves
  // the persisted ids against this workspace's live, non-archived property
  // definitions — ids from other workspaces or archived properties drop out.
  const subIssueRowProps = useSubIssueDisplayStore((s) => s.rowProperties);
  const subIssueRowPropertyIds = useSubIssueDisplayStore((s) => s.rowPropertyIds);
  // Store-backed (not useState) so the collapsed state survives leaving the
  // issue and navigating back within the session.
  const subIssuesCollapsed = useSubIssuesCollapseStore((s) =>
    s.collapsedIssueIds.has(issueId),
  );
  const setSubIssuesCollapsedFor = useSubIssuesCollapseStore(
    (s) => s.setCollapsed,
  );
  const setSubIssuesCollapsed = useCallback(
    (update: boolean | ((prev: boolean) => boolean)) => {
      const prev = useSubIssuesCollapseStore
        .getState()
        .collapsedIssueIds.has(issueId);
      setSubIssuesCollapsedFor(
        issueId,
        typeof update === "function" ? update(prev) : update,
      );
    },
    [issueId, setSubIssuesCollapsedFor],
  );

  // Selection store is global (workspace-scoped); clear it whenever this
  // issue detail is mounted or switched, so leftover selections from the
  // main list view (or another sub-issue list) don't leak into this one.
  const clearSelection = useIssueSelectionStore((s) => s.clear);
  const selectedIds = useIssueSelectionStore((s) => s.selectedIds);
  const selectIds = useIssueSelectionStore((s) => s.select);
  const deselectIds = useIssueSelectionStore((s) => s.deselect);
  useEffect(() => {
    clearSelection();
    return clearSelection;
  }, [id, clearSelection]);

  const childIssueIds = useMemo(() => childIssues.map((c) => c.id), [childIssues]);
  const childSelectedCount = childIssueIds.filter((cid) =>
    selectedIds.has(cid),
  ).length;
  const allChildrenSelected =
    childIssueIds.length > 0 && childSelectedCount === childIssueIds.length;
  const someChildrenSelected = childSelectedCount > 0;
  const handleToggleSelectAllChildren = useCallback(() => {
    if (allChildrenSelected) deselectIds(childIssueIds);
    else selectIds(childIssueIds);
  }, [allChildrenSelected, childIssueIds, deselectIds, selectIds]);

  const loading = issueLoading;

  // Land on the comment or activity inside the scroll container.
  // The window widens to include the target, so its id is in the DOM by the time
  // this effect runs after commit.
  //
  // A message inside a folded resolved thread has no row of its own. Expand the
  // thread first; the effect re-runs once the rows are rebuilt.
  //
  // `scrollContainerEl` is in deps because the component early-returns a
  // loading skeleton while the issue query is pending. The scroll-container
  // ref populates only on the post-loading render, so it's the signal that
  // the timeline (and the deep-link target id) has actually rendered.
  useEffect(() => {
    if (!highlightTargetId || items.length === 0) return;
    // An explicit replay request (re-click on the already-open notification
    // row): the host cleared the memento entry and bumped the token, so
    // re-arm the landing guard and fall through to the jump.
    if (lastHighlightRequestTokenRef.current !== highlightRequestToken) {
      lastHighlightRequestTokenRef.current = highlightRequestToken;
      didHighlightRef.current = null;
    }
    if (didHighlightRef.current === highlightTargetId) return;
    // The deep link already landed before this mount (memento entry — a tab
    // switch back or an in-tab return). The restored scroll offset is the
    // state the user left, and the jump must not fight it. A fresh selection
    // clears the entry, so this only ever suppresses a *repeat* landing.
    if (consumedHighlightRef.current === highlightTargetId) {
      didHighlightRef.current = highlightTargetId;
      return;
    }

    const foldRoot = !highlightActivityId && foldedIn.get(highlightTargetId);
    if (foldRoot && highlightIdx < 0) {
      toggleResolvedExpand(foldRoot, true);
      return;
    }

    const el = document.getElementById(`${highlightActivityId ? "activity" : "comment"}-${highlightTargetId}`);
    const container = scrollContainerEl;
    if (!el || !container) return;

    didHighlightRef.current = highlightTargetId;
    if (highlightActivityId && highlightIdx >= 0) toggleActivityBlock(items[highlightIdx]!.id, false);
    release();
    // Record the landing in the memento so a remount that merely restores
    // this view (tab switch back) skips the jump instead of replaying it
    // over the restored scroll position.
    writeViewState(issueHighlightMementoKey(id), highlightTargetId);

    // Center the target comment WITHIN its own scroll container by driving the
    // container's scrollTop directly — never native scrollIntoView. Native
    // scrollIntoView is spec'd to scroll EVERY scrollable ancestor: on a cold
    // mount where the timeline is still growing (streaming agent), the inner
    // scroller can't satisfy centering on its own, so the scroll propagates up
    // and moves the desktop shell's `overflow:hidden` wrapper — shoving the
    // whole page, header included, off the top with no scrollbar to recover,
    // until a resize reflows it (#3929). Scoping the scroll to `container`
    // keeps it contained; re-centering across frames lands the comment
    // precisely once async heights (markdown, code highlight, streamed replies)
    // settle, instead of leaning on the ancestor scroll the way native did.
    //
    // The first scroll is synchronous, and nothing here is undone when this
    // effect re-runs: a live run or a page of history rebuilds `items` within
    // a frame or two, and cancelling then would lose the landing for good.
    const landing = landingRef.current;
    cancelAnimationFrame(landing.frame);
    window.clearTimeout(landing.fade);
    let frames = 0;
    let last = -1;
    const center = () => {
      if (!el.isConnected) return;
      const c = container.getBoundingClientRect();
      const e = el.getBoundingClientRect();
      const target = Math.max(
        0,
        container.scrollTop + (e.top - c.top) - (container.clientHeight - e.height) / 2,
      );
      container.scrollTop = target;
      // Content is still laying out → the centered offset keeps shifting; keep
      // re-centering until it stabilizes (within 1px) or we hit ~0.5s of frames.
      if (Math.abs(target - last) > 1 && ++frames < 30) {
        last = target;
        landing.frame = requestAnimationFrame(center);
      }
    };
    center();

    setHighlightedId(highlightTargetId);
    landing.fade = window.setTimeout(() => setHighlightedId(null), 2500);
  }, [highlightTargetId, highlightActivityId, highlightRequestToken, id, writeViewState, items, highlightIdx, foldedIn, scrollContainerEl, toggleResolvedExpand, toggleActivityBlock, release]);

  const descEditorRef = useRef<ContentEditorRef>(null);
  const descriptionEditingRef = useRef(false);
  const [descriptionConflictDraft, setDescriptionConflictDraft] = useState<string | null>(null);
  const descriptionAttachmentIdsRef = useRef<string[]>([]);
  const descriptionSaveInFlightRef = useRef(false);
  const descriptionSaveIssueIdRef = useRef(id);
  const pendingDescriptionSaveRef = useRef<{
    markdown: string;
    baseMarkdown: string;
    attachmentIds: string[];
  } | null>(null);
  // Keep the description editor mounted from the start. Unlike the empty
  // composer shells, a long rendered description cannot swap between
  // react-markdown and ProseMirror without small per-block height differences
  // accumulating into a visible scroll/layout jump. The chunked Markdown path
  // keeps this single eager editor affordable; title and composers stay lazy.
  const titleEditorRef = useRef<TitleEditorRef>(null);
  const titleBaseRef = useRef<string | undefined>(issue?.title);
  const [titleConflictDraft, setTitleConflictDraft] = useState<string | null>(null);
  // Bumped when a conflicting title draft is discarded. TitleEditor reads its
  // text from `defaultValue` at mount and exposes no imperative setter, so
  // remounting is the only way to put the server's title back in the editor.
  const [titleResetToken, setTitleResetToken] = useState(0);
  useEffect(() => {
    setTitleConflictDraft(null);
    setDescriptionConflictDraft(null);
    titleBaseRef.current = undefined;
    descriptionAttachmentIdsRef.current = [];
    descriptionSaveInFlightRef.current = false;
    descriptionSaveIssueIdRef.current = id;
    pendingDescriptionSaveRef.current = null;
  }, [id]);
  const titleLazy = useLazyEditor({ editorRef: titleEditorRef, resetKey: id });
  const { isDragOver: descDragOver, dropZoneProps: descDropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((file) => descEditorRef.current?.uploadFile(file)),
  });
  // Pending uploads in the description editor. We don't pass `issueId` on
  // upload (to avoid orphaning attachments when the user deletes the file
  // from the markdown), so they start unattached and we re-bind them via
  // `attachment_ids` on the next description save. Drives editor previews
  // so text/code attachments show an Eye before the bind round-trips.
  const [descPendingAttachments, setDescPendingAttachments] = useState<Attachment[]>([]);
  const descPendingAttachmentsRef = useRef<Attachment[]>([]);
  // Memoized because the image sequence below keys off this array: without it
  // the concat branch hands a fresh reference to every render and rebuilds the
  // whole issue's sequence on each one.
  const descEditorAttachments = useMemo(
    () =>
      descPendingAttachments.length > 0
        ? [...(issueAttachments ?? []), ...descPendingAttachments]
        : issueAttachments,
    [issueAttachments, descPendingAttachments],
  );

  // Every image in this issue, in the order the page renders them: the
  // description first, then each message (MUL-5752). Built from data rather than the DOM
  // because only the newest window is rendered.
  //
  // A resolved thread that is currently collapsed still contributes its
  // images: they belong to the issue and are one click from being on screen,
  // so leaving them out would make the counter change depending on which
  // threads happen to be folded.
  const imageSequence = useMemo(() => {
    const blocks: ImageSequenceBlock[] = [
      { content: issue?.description, attachments: descEditorAttachments },
    ];
    for (const entry of contiguousTimeline(timeline, firstCommentId)) {
      if (entry.type === "comment") blocks.push({ content: entry.content, attachments: entry.attachments });
    }
    return collectImageSequence(blocks);
  }, [issue?.description, descEditorAttachments, timeline, firstCommentId]);

  const handleDescriptionUpload = useCallback(
    async (file: File) => {
      const result = await uploadWithToast(file);
      if (result) {
        descPendingAttachmentsRef.current = [
          ...descPendingAttachmentsRef.current,
          result,
        ];
        setDescPendingAttachments(descPendingAttachmentsRef.current);
      }
      return result;
    },
    [uploadWithToast],
  );

  useEffect(() => {
    descPendingAttachmentsRef.current = [];
    setDescPendingAttachments([]);
  }, [id]);

  // Shared issue actions (mutations, pin, copy-link, modal dispatch, etc.).
  // Called before the `if (!issue)` early return so hook order stays stable.
  const actions = useIssueActions(issue);
  const handleUpdateField = actions.updateField;

  // Labels live in their own query (not on the issue body) — fetch the count
  // here so seeding can decide whether the "Labels" optional row should be
  // shown for an issue that already has labels attached.
  const { data: attachedLabels = [] } = useQuery(issueLabelsOptions(wsId, id));
  const attachedLabelsCount = attachedLabels.length;

  // Custom property catalog. Includes archived definitions: an issue can
  // still carry a value written before the archive, and that row must stay
  // renderable (read-only) until someone clears it.
  const { data: workspaceProperties = [] } = useQuery(propertyListOptions(wsId, true));

  // Sub-issue rows only surface live definitions: the display picker offers
  // non-archived properties, and chips render only ids that resolve here.
  const activeWorkspaceProperties = useMemo(
    () => workspaceProperties.filter((p) => p.archived !== true),
    [workspaceProperties],
  );
  const subIssueCustomProps = useMemo(
    () =>
      subIssueRowPropertyIds
        .map((pid) => activeWorkspaceProperties.find((p) => p.id === pid))
        .filter((p): p is IssueProperty => !!p),
    [subIssueRowPropertyIds, activeWorkspaceProperties],
  );

  // Seed the visible-optional-props set:
  //   - on issue switch, reset to whichever fields are currently set
  //   - on the SAME issue, additively pick up fields the user just set
  //     (so the row stays visible after they edit + clear in one session)
  // Removal happens only on issue switch — never on clear.
  const seededIssueIdRef = useRef<string | null>(null);
  useEffect(() => {
    if (!issue) return;
    if (seededIssueIdRef.current !== issue.id) {
      seededIssueIdRef.current = issue.id;
      setAutoOpenProp(null);
      setAutoOpenCustomProp(null);
      const seed = new Set<OptionalPropKey>();
      for (const k of OPTIONAL_PROP_KEYS) {
        if (isOptionalPropSet(issue, k, attachedLabelsCount)) seed.add(k);
      }
      setVisibleOptionalProps(seed);
      setVisibleCustomProps(new Set(Object.keys(issue.properties ?? {})));
      return;
    }
    setVisibleOptionalProps((prev) => {
      let next = prev;
      for (const k of OPTIONAL_PROP_KEYS) {
        if (isOptionalPropSet(issue, k, attachedLabelsCount) && !next.has(k)) {
          if (next === prev) next = new Set(prev);
          next.add(k);
        }
      }
      return next;
    });
    setVisibleCustomProps((prev) => {
      let next = prev;
      for (const propertyId of Object.keys(issue.properties ?? {})) {
        if (!next.has(propertyId)) {
          if (next === prev) next = new Set(prev);
          next.add(propertyId);
        }
      }
      return next;
    });
  }, [issue, attachedLabelsCount]);

  const addOptionalProp = useCallback(
    (key: OptionalPropKey) => {
      setVisibleOptionalProps((prev) => {
        if (prev.has(key)) return prev;
        const next = new Set(prev);
        next.add(key);
        return next;
      });
      setAutoOpenProp(key);
      // Dismiss the "+ Add property" popover so it doesn't sit stacked
      // behind the picker we're about to auto-open.
      setAddPropPopoverOpen(false);
    },
    [],
  );

  const addCustomProp = useCallback((propertyId: string) => {
    setVisibleCustomProps((prev) => {
      if (prev.has(propertyId)) return prev;
      const next = new Set(prev);
      next.add(propertyId);
      return next;
    });
    setAutoOpenCustomProp(propertyId);
    setAddPropPopoverOpen(false);
  }, []);

  // Clear the auto-open flag after the next render so pickers (which read
  // `defaultOpen` once via a useState initializer) keep the open state they
  // captured on mount, but later interactions don't re-trigger it.
  useEffect(() => {
    if (autoOpenProp === null) return;
    setAutoOpenProp(null);
  }, [autoOpenProp]);

  useEffect(() => {
    if (autoOpenCustomProp === null) return;
    setAutoOpenCustomProp(null);
  }, [autoOpenCustomProp]);

  const {
    groupRef, composerRef, toggle: toggleDesktopSidebar, onLayoutChange, onTransitionEnd, release: releaseSidebarToggle,
  } = useIssueSidebarToggle({
    issueId: id,
    scroller: scrollContainerEl,
    following: atEnd,
    panelRef: sidebarRef,
    beginToggle: beginDesktopSidebarToggle,
    motionEnabled: desktopSidebarMotionEnabled,
    open: desktopSidebarOpen,
  });

  useLayoutEffect(() => {
    if (fileDock.visible) releaseSidebarToggle();
  }, [fileDock.visible, releaseSidebarToggle]);

  useLayoutEffect(() => {
    if (fileDock.visible || fileDock.exiting || !focusDetails.current || !toggleRef.current) return;
    focusDetails.current = false;
    toggleRef.current.focus({ preventScroll: true });
  }, [sidebarOpen, fileDock.visible, fileDock.exiting]);
  const handleToggleSidebar = useCallback(() => {
    focusDetails.current = !isMobile;
    if (fileDock.visible || fileDock.exiting) {
      if (fileDock.visible) fileDock.hide();
      if (sidebarOpen) return;
      if (!isMobile) {
        // The Pin layout already animates the two panels and holds the log.
        toggleDesktopSidebar(false);
        return;
      }
    }
    if (isMobile) setMobileSidebarOpen((open) => !open);
    else toggleDesktopSidebar();
  }, [isMobile, toggleDesktopSidebar, fileDock, sidebarOpen]);

  useRightSidebarShortcut(rightSidebarShortcutTargetRef, handleToggleSidebar);

  // Keep the identity value stable across unrelated issue-detail updates so
  // context consumers only re-render when the owning issue changes identity.
  const resolvedIssueId = issue?.id;
  const resolvedIssueIdentifier = issue?.identifier;
  const queryClient = useQueryClient();
  const currentIssueRenderContext = useMemo(
    () =>
      resolvedIssueId && resolvedIssueIdentifier
        ? {
            id: resolvedIssueId,
            identifier: resolvedIssueIdentifier,
            onJumpToComment: setPendingJumpId,
            cachedIdentifier: (targetId: string) =>
              queryClient.getQueryData<Issue>(issueKeys.detail(wsId, targetId))?.identifier,
          }
        : null,
    [resolvedIssueId, resolvedIssueIdentifier, queryClient, wsId],
  );

  if (loading) {
    if (researchTarget) return <div className={cn(CONVERSATION_COLUMN, "py-4")}><TimelineSkeleton /></div>;
    return <IssueDetailSkeleton leading={leadingAction} />;
  }

  if (!issue) {
    return <IssueNotFound showBackLink={!onDelete} leading={leadingAction} />;
  }

  const persistDescriptionSave = (
    draft: { markdown: string; baseMarkdown: string; attachmentIds: string[] },
  ) => {
    descriptionSaveInFlightRef.current = true;
    handleUpdateField(
      {
        description: draft.markdown,
        description_base: draft.baseMarkdown,
        attachment_ids:
          draft.attachmentIds.length > 0 ? draft.attachmentIds : undefined,
      },
      {
        onSuccess: (serverIssue) => {
          if (descriptionSaveIssueIdRef.current !== id) return;
          setDescriptionConflictDraft(null);
          descriptionSaveInFlightRef.current = false;
          const pending = pendingDescriptionSaveRef.current;
          pendingDescriptionSaveRef.current = null;
          if (pending) {
            // Usually the accepted document is exactly what we submitted. If
            // the server appended late channel media, keep the submitted body
            // as the next editor baseline: the server can recognize that the
            // only delta is media the editor never saw and preserve it again.
            const nextBase = serverIssue.description === draft.markdown
              ? serverIssue.description
              : draft.markdown;
            persistDescriptionSave({ ...pending, baseMarkdown: nextBase });
          }
        },
        onError: (error) => {
          if (descriptionSaveIssueIdRef.current !== id) return;
          descriptionSaveInFlightRef.current = false;
          const pending = pendingDescriptionSaveRef.current;
          pendingDescriptionSaveRef.current = null;
          if (errorCode(error) === "revision_conflict") {
            const latest = pending ?? draft;
            descriptionAttachmentIdsRef.current = latest.attachmentIds;
            setDescriptionConflictDraft(latest.markdown);
          }
        },
      },
    );
  };

  const queueDescriptionSave = (
    draft: { markdown: string; baseMarkdown: string; attachmentIds: string[] },
  ) => {
    descriptionAttachmentIdsRef.current = draft.attachmentIds;
    if (descriptionSaveInFlightRef.current) {
      pendingDescriptionSaveRef.current = draft;
      return;
    }
    persistDescriptionSave(draft);
  };

  const subscriptionControls = (
    <div className="flex flex-wrap items-center gap-2">
                {/* A delegated subscription is one the user never opted into
                    by hand — their agent created this issue for them. Saying
                    so is what keeps it from reading as the product quietly
                    adding them to things (MUL-5483). */}
                {isSubscribed && subscriptionReason === "delegated" && (
                  <Tooltip>
                    {/* Quiet surface, not plain body text: this is metadata
                        explaining a state, and must not read as a second
                        action sitting next to Unsubscribe. Uses the shared
                        caption role rather than an ad-hoc size (MUL-5451). */}
                    <TooltipTrigger className="cursor-default rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                      {t(($) => $.detail.delegated_subscription_badge)}
                    </TooltipTrigger>
                    <TooltipContent side="top" className="max-w-64">
                      {t(($) => $.detail.delegated_subscription_hint)}
                    </TooltipContent>
                  </Tooltip>
                )}
                {/* Nothing until the subscribers query resolves: the default
                    empty list reads as "not subscribed" for everyone, so
                    rendering it flashes Subscribe at someone who is already
                    subscribed, and a click landing in that window sends a
                    subscribe instead of the unsubscribe they meant. An
                    unresolved state is better shown as no control than as the
                    wrong one (MUL-5714). */}
                {subscriptionKnown &&
                  (!isSubscribed || (childCountKnown && childIssues.length === 0) ? (
                    /* One button, no menu, when there is nothing for the
                       subtree option to cover. This is the root-only path
                       (opt_out_scope='issue'), NOT the subtree one: even at
                       zero children the two are different server writes,
                       because a subtree tombstone also keeps FUTURE children
                       from re-subscribing the user
                       (server/pkg/db/queries/subscriber.sql). Declining one
                       issue must not silently opt someone out of a tree that
                       does not exist yet. While the child count is unknown we
                       keep the menu below — it never picks a scope for the
                       user. */
                    <button
                      type="button"
                      onClick={handleToggleSubscribe}
                      disabled={togglePending || !user?.id}
                      className={SUBSCRIPTION_ACTION_CLASS}
                    >
                      {isSubscribed
                        ? t(($) => $.detail.unsubscribe)
                        : t(($) => $.detail.subscribe)}
                    </button>
                  ) : (
                    <DropdownMenu>
                      <DropdownMenuTrigger
                        disabled={togglePending || subtreePending || !user?.id}
                        className={SUBSCRIPTION_ACTION_CLASS}
                      >
                        {t(($) => $.detail.unsubscribe)}
                      </DropdownMenuTrigger>
                      {/* onClick, not onSelect: Base UI's Menu.Item exposes no
                          onSelect (that is the Radix spelling), and because its
                          props extend the full div attribute set, an onSelect
                          typechecks and silently lands on the DOM node as the
                          native text-selection event — the handler never runs
                          (MUL-5710). */}
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem
                          onClick={handleToggleSubscribe}
                          disabled={togglePending}
                        >
                          {t(($) => $.detail.unsubscribe_this)}
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onClick={handleUnsubscribeSubtree}
                          disabled={subtreePending}
                        >
                          {t(($) => $.detail.unsubscribe_subtree)}
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  ))}
                <Popover>
                  <PopoverTrigger className="cursor-pointer hover:opacity-80 transition-opacity">
                    {subscribers.length > 0 ? (
                      <AvatarGroup>
                        {subscribers.slice(0, 4).map((sub) => (
                          <ActorAvatar
                            key={`${sub.user_type}-${sub.user_id}`}
                            actorType={sub.user_type}
                            actorId={sub.user_id}
                            size="md"
                            enableHoverCard
                          />
                        ))}
                        {subscribers.length > 4 && (
                          <AvatarGroupCount>+{subscribers.length - 4}</AvatarGroupCount>
                        )}
                      </AvatarGroup>
                    ) : (
                      <span className="flex items-center justify-center h-6 w-6 rounded-full border border-dashed border-muted-foreground/30 text-muted-foreground">
                        <Users className="h-3 w-3" />
                      </span>
                    )}
                  </PopoverTrigger>
                  <SubscriberPopoverContent
                    members={members}
                    agents={agents}
                    subscribers={subscribers}
                    toggleSubscriber={toggleSubscriber}
                    togglesDisabled={
                      !subscriptionKnown || togglePending || !user?.id
                    }
                    t={t}
                  />
                </Popover>
    </div>
  );

  // Everything about the issue that is not a message.
  const showDetails = sidebarOpen && !fileDock.visible && !fileDock.exiting;
  const toggleLabel = t(($) => showDetails ? $.detail.hide_details : $.detail.show_details);
  const toggleDetails = (
    <Button
      ref={toggleRef}
      variant="ghost"
      size="icon-sm"
      aria-label={toggleLabel}
      title={toggleLabel}
      aria-controls={showDetails ? detailsId : undefined}
      aria-expanded={showDetails}
      className="shrink-0 text-muted-foreground pointer-coarse:size-10"
      onClick={handleToggleSidebar}
    >
      {showDetails ? <PanelRightClose /> : <PanelRightOpen />}
    </Button>
  );
  const sidebarContent = (
    <div id={detailsId} className="space-y-5">
      <div className="sticky top-0 z-20 -mx-4 -mt-4 flex h-12 items-center justify-between border-b bg-background pr-3 pl-5 text-body font-medium">
        {isMobile ? <SheetTitle>{t(($) => $.detail.issue_details)}</SheetTitle> : t(($) => $.detail.issue_details)}
        {showDetails && toggleDetails}
      </div>
      <div className="px-2">
          {titleLazy.active && (
            <div className={titleLazy.ready ? undefined : "hidden"}>
              <TitleEditor
                key={`title-${id}-${titleResetToken}`}
                ref={titleEditorRef}
                defaultValue={titleConflictDraft ?? issue.title}
                placeholder={t(($) => $.detail.title_placeholder)}
                className="w-full text-title font-semibold leading-snug"
                onReady={titleLazy.onReady}
                onBlur={(value) => {
                  const trimmed = value.trim();
                  if (trimmed && trimmed !== issue.title) {
                    handleUpdateField({
                      title: trimmed,
                      title_base: titleBaseRef.current,
                    }, {
                      onSuccess: (serverIssue) => {
                        setTitleConflictDraft(null);
                        titleBaseRef.current = serverIssue.title;
                      },
                      onError: (error) => {
                        if (errorCode(error) === "revision_conflict") {
                          setTitleConflictDraft(trimmed);
                        }
                      },
                    });
                  }
                  // Editing exposes the raw LaTeX source. Restore the static
                  // renderer on blur so the heading does not remain in source
                  // form for the rest of the issue-detail session.
                  titleLazy.deactivate();
                }}
              />
            </div>
          )}
          {!titleLazy.ready && (
            <div
              role="button"
              tabIndex={0}
              data-testid="issue-title-display"
              className="w-full cursor-text text-title font-semibold leading-snug"
              onClick={(e) => {
                // A drag-selection (copying the title) must not summon the editor.
                const sel = window.getSelection();
                if (sel && !sel.isCollapsed) return;
                titleBaseRef.current = issue.title;
                titleLazy.activate({ x: e.clientX, y: e.clientY });
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  titleBaseRef.current = issue.title;
                  titleLazy.activate();
                }
              }}
            >
              <InlineMathText>{issue.title}</InlineMathText>
            </div>
          )}
          {titleConflictDraft !== null ? (
            <RevisionConflictCompare
              className="mt-2"
              title={t(($) => $.revision.compare_title)}
              serverLabel={t(($) => $.revision.server_version)}
              localLabel={t(($) => $.revision.local_version)}
              serverValue={issue.title}
              localValue={titleConflictDraft}
              serverAction={(
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    // Local-only: the server already holds this title, so
                    // discarding writes nothing. The remount is what puts it
                    // back into the editor (see titleResetToken).
                    setTitleConflictDraft(null);
                    titleBaseRef.current = issue.title;
                    setTitleResetToken((token) => token + 1);
                  }}
                >
                  {t(($) => $.revision.use_server)}
                </Button>
              )}
              localAction={(
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const draft = titleConflictDraft.trim();
                    if (!draft) return;
                    handleUpdateField(
                      { title: draft, title_base: issue.title },
                      {
                        onSuccess: (serverIssue) => {
                          setTitleConflictDraft(null);
                          titleBaseRef.current = serverIssue.title;
                        },
                      },
                    );
                  }}
                >
                  {t(($) => $.revision.keep_local)}
                </Button>
              )}
            />
          ) : null}

          {parentIssue && !issue.source_context && (
            <AppLink
              href={paths.issueDetail(parentIssue.id)}
              className="mt-2 inline-flex max-w-full items-center gap-1.5 text-caption text-muted-foreground hover:text-foreground transition-colors group/parent"
            >
              <span className="font-medium shrink-0">{t(($) => $.detail.sub_issue_of)}</span>
              <StatusIcon
                  status={parentIssue.status}
                  category={issueStatusCategory(parentIssue) ?? undefined}
                  className="h-3.5 w-3.5 shrink-0"
                />
              <span className="tabular-nums shrink-0">{parentIssue.identifier}</span>
              <span className="truncate group-hover/parent:text-foreground">
                {parentIssue.title}
              </span>
              {parentChildIssues.length > 0 && (() => {
                const done = parentChildIssues.filter((c) => issueBehavesAs(c, "done")).length;
                return (
                  <span className="ml-1 inline-flex items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5 shrink-0">
                    <ProgressRing done={done} total={parentChildIssues.length} size={11} />
                    <span className="tabular-nums text-micro font-medium">
                      {done}/{parentChildIssues.length}
                    </span>
                  </span>
                );
              })()}
            </AppLink>
          )}

          {issue.source_context && (
            <SourceContextBadge
              context={issue.source_context}
              parentIssue={parentIssue}
              parentProgress={parentChildIssues.length > 0
                ? {
                    done: parentChildIssues.filter((child) => issueBehavesAs(child, "done")).length,
                    total: parentChildIssues.length,
                  }
                : undefined}
              refetchIssue={async () => {
                const result = await refetchIssue();
                return result.isError ? null : result.data;
              }}
            />
          )}
      </div>

      {/* Properties */}
      <div>
        <button
          type="button"
          className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-2 hover:bg-accent/70 ${propertiesOpen ? "" : "text-muted-foreground hover:text-foreground"}`}
          onClick={() => setPropertiesOpen(!propertiesOpen)}
        >
          {t(($) => $.detail.section_properties)}
          <ChevronRight className={`!size-3 shrink-0 stroke-[2.5] text-muted-foreground transition-transform ${propertiesOpen ? "rotate-90" : ""}`} />
        </button>
        {propertiesOpen && <div className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-0.5 pl-2">
          {/* Core props — always rendered. */}
          <PropRow label={t(($) => $.detail.prop_status)}>
            <StatusPicker status={issue.status} onUpdate={handleUpdateField} align="start" />
          </PropRow>
          <PropRow label={t(($) => $.detail.prop_assignee)}>
            <AssigneePicker assigneeType={issue.assignee_type} assigneeId={issue.assignee_id} onUpdate={handleUpdateField} align="start" />
          </PropRow>
          <PropRow label={t(($) => $.detail.prop_project)}>
            <ProjectPicker
              projectId={issue.project_id}
              onUpdate={handleUpdateField}
            />
          </PropRow>

          {directNode && researchScope && !researchTarget && (
            <AppLink className="flex min-w-0 items-center gap-1.5 py-1 text-caption text-muted-foreground hover:underline"
              href={treeNodeHref(paths.projectDetail(researchScope.projectId), directNode.id)}>
              <Network aria-hidden className="size-4 shrink-0" />
              <span className="truncate">{projects(($) => $.telemetry.open_tree_node, { title: directNode.title })}</span>
            </AppLink>
          )}

          {/* Optional props — rendered only when set on the issue OR added
              via "+ Add property" in this session. Row order follows the
              order of `OPTIONAL_PROP_KEYS`. */}
          {visibleOptionalProps.has("priority") && (
            <PropRow label={t(($) => $.detail.prop_priority)}>
              <PriorityPicker
                priority={issue.priority}
                onUpdate={handleUpdateField}
                align="start"
                defaultOpen={autoOpenProp === "priority"}
              />
            </PropRow>
          )}
          {issue.parent_issue_id != null && visibleOptionalProps.has("stage") && (
            <PropRow label={t(($) => $.detail.prop_stage)}>
              <StagePicker
                stage={issue.stage}
                onUpdate={handleUpdateField}
                maxStage={maxSiblingStage(parentChildIssues)}
                align="start"
                defaultOpen={autoOpenProp === "stage"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("start_date") && (
            <PropRow label={t(($) => $.detail.prop_start_date)}>
              <StartDatePicker
                startDate={issue.start_date}
                onUpdate={handleUpdateField}
                defaultOpen={autoOpenProp === "start_date"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("due_date") && (
            <PropRow label={t(($) => $.detail.prop_due_date)}>
              <DueDatePicker
                dueDate={issue.due_date}
                onUpdate={handleUpdateField}
                defaultOpen={autoOpenProp === "due_date"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("labels") && (
            <PropRow label={t(($) => $.detail.prop_labels)}>
              <LabelPicker
                issueId={issue.id}
                align="start"
                defaultOpen={autoOpenProp === "labels"}
              />
            </PropRow>
          )}

          {/* Custom properties — same progressive disclosure as the
              built-in optional props: a row renders when the issue has a
              value OR the user added the property this session. Archived
              definitions render read-only until their value is cleared. */}
          {workspaceProperties
            .filter(
              (p) =>
                issue.properties?.[p.id] !== undefined ||
                (!p.archived && visibleCustomProps.has(p.id)),
            )
            .map((p) => (
              <PropRow
                key={p.id}
                label={
                  <>
                    <PropertyIcon property={p} className="size-3.5 text-caption" />
                    <span className="truncate">{p.name}</span>
                  </>
                }
              >
                <CustomPropertyValueEditor
                  issue={issue}
                  property={p}
                  defaultOpen={autoOpenCustomProp === p.id}
                />
              </PropRow>
            ))}

          {/* "+ Add property" — opens a Popover listing optional fields
              not yet displayed. Hidden once every optional field is on
              screen. Sits inside the same grid as a full-row, with its
              own padding so the visual rhythm follows the rows above. */}
          {(OPTIONAL_PROP_KEYS.some((k) => !visibleOptionalProps.has(k) && (k !== "stage" || issue.parent_issue_id != null)) ||
            workspaceProperties.some((p) => !p.archived && !visibleCustomProps.has(p.id) && issue.properties?.[p.id] === undefined)) && (
            <div className="col-span-2 mt-1">
              <Popover open={addPropPopoverOpen} onOpenChange={setAddPropPopoverOpen}>
                <PopoverTrigger
                  className="flex items-center gap-1.5 rounded-md px-2 py-1 -mx-2 text-caption text-muted-foreground hover:bg-accent/50 hover:text-foreground transition-colors"
                >
                  <Plus className="h-3 w-3 shrink-0" />
                  <span>{t(($) => $.detail.add_property_action)}</span>
                </PopoverTrigger>
                {/* Item visuals mirror the inspector rows' typography
                    (text-caption, muted icons) and each option leads with the
                    icon the resulting picker uses, so the dropdown reads
                    as a preview of what will show up below. */}
                <PopoverContent align="start" className="w-44 p-1">
                  {OPTIONAL_PROP_KEYS.filter((k) => !visibleOptionalProps.has(k) && (k !== "stage" || issue.parent_issue_id != null)).map((k) => (
                    <button
                      key={k}
                      type="button"
                      onClick={() => addOptionalProp(k)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-caption text-foreground transition-colors hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
                    >
                      {k === "priority" && (
                        <PriorityIcon priority="medium" inheritColor className="text-muted-foreground" />
                      )}
                      {k === "stage" && (
                        <Milestone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      {k === "start_date" && (
                        <CalendarClock className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      {k === "due_date" && (
                        <CalendarDays className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      {k === "labels" && (
                        <Tag className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      <span className="truncate">
                        {k === "priority" && t(($) => $.detail.prop_priority)}
                        {k === "stage" && t(($) => $.detail.prop_stage)}
                        {k === "start_date" && t(($) => $.detail.prop_start_date)}
                        {k === "due_date" && t(($) => $.detail.prop_due_date)}
                        {k === "labels" && t(($) => $.detail.prop_labels)}
                      </span>
                    </button>
                  ))}
                  {(() => {
                    const addable = workspaceProperties.filter(
                      (p) =>
                        !p.archived &&
                        !visibleCustomProps.has(p.id) &&
                        issue.properties?.[p.id] === undefined,
                    );
                    if (addable.length === 0) return null;
                    return (
                      <>
                        <div className="my-1 h-px bg-border" />
                        {addable.map((p) => (
                          <button
                            key={p.id}
                            type="button"
                            onClick={() => addCustomProp(p.id)}
                            className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-caption text-foreground transition-colors hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
                          >
                            {p.icon ? (
                              <PropertyIcon property={p} className="size-3.5 text-caption" />
                            ) : (
                              <SlidersHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                            )}
                            <span className="truncate">{p.name}</span>
                          </button>
                        ))}
                      </>
                    );
                  })()}
                </PopoverContent>
              </Popover>
            </div>
          )}
        </div>}
      </div>

      <div>
        <button
          type="button"
          className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-2 hover:bg-accent/70 ${descriptionOpen ? "" : "text-muted-foreground hover:text-foreground"}`}
          onClick={() => setDescriptionOpen(!descriptionOpen)}
        >
          {t(($) => $.detail.section_description)}
          <ChevronRight className={`!size-3 shrink-0 stroke-[2.5] text-muted-foreground transition-transform ${descriptionOpen ? "rotate-90" : ""}`} />
        </button>
        <div className={cn("max-h-[50vh] overflow-y-auto", !descriptionOpen && "hidden")}>
          <div
            {...descDropZoneProps}
            className="relative rounded-lg pl-2"
            onFocusCapture={() => {
              if (!descriptionEditingRef.current) {
                descriptionEditingRef.current = true;
              }
            }}
            onBlurCapture={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget)) {
                descriptionEditingRef.current = false;
              }
            }}
          >
            <ContentEditor
              ref={descEditorRef}
              key={id}
              value={descriptionConflictDraft ?? issue.description ?? ""}
              placeholder={t(($) => $.detail.desc_placeholder)}
              onUpdate={(md, baseMarkdown) => {
                // Bind any pending uploads still referenced in the markdown
                // so they appear in `issueAttachments` after refresh and the
                // editor's text/code preview keeps working past reload.
                //
                // Match with `contentReferencesAttachment`, NOT `md.includes(a.url)`:
                // the editor persists the durable `markdownLink`
                // (`/api/attachments/<id>/download` / `markdown_url`) into the
                // body, never the raw storage `a.url`. A bare `md.includes(a.url)`
                // therefore never matches, so the upload is never linked via
                // `attachment_ids`. After reload it's absent from
                // `issueAttachments`, the renderer can't resolve it to a
                // freshly-signed `download_url`, and the persisted auth-gated
                // download endpoint fails to load as a native <img> on clients
                // whose origin isn't the API host (Desktop/Electron, mobile
                // webview) — while still working on web via the cookie/proxy.
                // This mirrors the comment/reply/chat composers, which already
                // bind via `contentReferencesAttachment` (MUL-3130 / MUL-3192).
                const ids = descPendingAttachmentsRef.current
                  .filter((a) => contentReferencesAttachment(md, a))
                  .map((a) => a.id);
                queueDescriptionSave({
                  markdown: md,
                  baseMarkdown,
                  attachmentIds: ids,
                });
              }}
              onUploadFile={handleDescriptionUpload}
              debounceMs={1500}
              // Closing the issue modal must save what the user last saw —
              // without the flush, a paste followed by a quick close loses
              // the image markdown and its attachment_ids bind (MUL-3254).
              flushPendingOnUnmount
              currentIssueId={id}
              attachments={descEditorAttachments}
            />

            <IssueInputScheduleHint persisted content={descriptionConflictDraft ?? issue.description ?? ""} />

            {descriptionConflictDraft !== null ? (
              <RevisionConflictCompare
                className="mt-3"
                title={t(($) => $.revision.compare_description)}
                serverLabel={t(($) => $.revision.server_version)}
                localLabel={t(($) => $.revision.local_version)}
                serverValue={issue.description || ""}
                localValue={descriptionConflictDraft}
                serverAction={(
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      // The editor is dirty — that is why this conflict
                      // exists — so the `value` prop cannot land: ContentEditor
                      // deliberately refuses to clobber unsaved bytes.
                      // adoptContent is the explicit "take this content"
                      // channel and applies without emitting an update, so
                      // discarding never writes.
                      descEditorRef.current?.adoptContent(issue.description || "");
                      descriptionAttachmentIdsRef.current = [];
                      pendingDescriptionSaveRef.current = null;
                      setDescriptionConflictDraft(null);
                    }}
                  >
                    {t(($) => $.revision.use_server)}
                  </Button>
                )}
                localAction={(
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      handleUpdateField(
                        {
                          description: descriptionConflictDraft,
                          description_base: issue.description || "",
                          attachment_ids:
                            descriptionAttachmentIdsRef.current.length > 0
                              ? descriptionAttachmentIdsRef.current
                              : undefined,
                        },
                        {
                          onSuccess: () => {
                            setDescriptionConflictDraft(null);
                          },
                        },
                      );
                    }}
                  >
                    {t(($) => $.revision.keep_local)}
                  </Button>
                )}
              />
            ) : null}

            <div className="flex items-center gap-1 mt-3">
              <ReactionBar
                reactions={issueReactions}
                currentUserId={user?.id}
                onToggle={handleToggleIssueReaction}
                getActorName={getActorName}
              />
              <FileUploadButton
                size="sm"
                multiple
                onSelect={(file) => descEditorRef.current?.uploadFile(file)}
              />
            </div>
            {descDragOver && <FileDropOverlay />}
          </div>
        </div>
      </div>

          {/* Sub-issues — Linear-style */}
          {childIssues.length === 0 && (
            <div className="pl-2">
              <button
                type="button"
                className="inline-flex items-center gap-1.5 text-caption text-muted-foreground hover:text-foreground transition-colors"
                onClick={() => actions.openCreateSubIssue()}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t(($) => $.detail.add_sub_issues)}</span>
              </button>
            </div>
          )}
          {childIssues.length > 0 && (() => {
            const doneCount = childIssues.filter((c) => issueBehavesAs(c, "done")).length;
            return (
              // Provider hosts the shared right-click actions menu the rows
              // delegate to (one singleton menu, not one per row).
              <IssueContextMenuProvider>
              <div className="group/sub-issues">
                {/* Header */}
                <div className="flex items-center gap-2 mb-2">
                  <button
                    type="button"
                    onClick={() => setSubIssuesCollapsed((v) => !v)}
                    className="flex items-center gap-1.5 text-caption font-medium text-foreground hover:text-foreground/80 transition-colors"
                  >
                    <ChevronDown
                      className={cn(
                        "h-3.5 w-3.5 text-muted-foreground transition-transform",
                        subIssuesCollapsed && "-rotate-90",
                      )}
                    />
                    <span>{t(($) => $.detail.sub_issues_label)}</span>
                  </button>
                  <div className="inline-flex items-center gap-1.5 rounded-full bg-muted/60 px-2 py-0.5">
                    <ProgressRing done={doneCount} total={childIssues.length} size={11} />
                    <span className="text-micro text-muted-foreground tabular-nums font-medium">
                      {doneCount}/{childIssues.length}
                    </span>
                  </div>
                  {/* issue.id, not the route param — the endpoint takes a
                      UUID and the route may carry a human-readable id. */}
                  <SubIssuesAgentWorkingChip parentIssueId={issue.id} />
                  <input
                    type="checkbox"
                    checked={allChildrenSelected}
                    ref={(el) => {
                      if (el) el.indeterminate = someChildrenSelected && !allChildrenSelected;
                    }}
                    onChange={handleToggleSelectAllChildren}
                    aria-label="Select all sub-issues"
                    className={cn(
                      "ml-1 cursor-pointer accent-primary transition-opacity",
                      someChildrenSelected
                        ? "opacity-100"
                        : "opacity-0 group-hover/sub-issues:opacity-100 focus-visible:opacity-100",
                    )}
                  />
                  <div className="ml-auto flex items-center gap-0.5">
                    <SubIssueDisplayPopover workspaceProperties={activeWorkspaceProperties} />
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <button
                            type="button"
                            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                            onClick={() => actions.openCreateSubIssue()}
                            aria-label={t(($) => $.detail.add_sub_issue_aria)}
                          >
                            <Plus className="h-4 w-4" />
                          </button>
                        }
                      />
                      <TooltipContent side="bottom">{t(($) => $.detail.add_sub_issue_tooltip)}</TooltipContent>
                    </Tooltip>
                  </div>
                </div>

                {/* Inline batch toolbar — appears next to the rows when
                    selections exist, instead of as a far-away fixed bar. */}
                <BatchActionToolbar issues={childIssues} placement="inline" />

                {/* List */}
                {!subIssuesCollapsed && (() => {
                  const groups = groupSubIssuesByStage(childIssues);
                  const staged = childIssues.some((c) => c.stage != null);
                  return (
                    <div className="overflow-hidden rounded-lg border bg-card/30 divide-y divide-border/60">
                      {groups.map(({ stage: groupStage, items }) => (
                        <Fragment key={groupStage ?? "unstaged"}>
                          {staged && (
                            <div className="bg-muted/40 px-3 py-1 text-micro font-medium uppercase tracking-wider text-muted-foreground">
                              {groupStage == null
                                ? t(($) => $.stage.none)
                                : t(($) => $.stage.value, { n: groupStage })}
                            </div>
                          )}
                          {items.map((child) => (
                            <SubIssueRow
                              key={child.id}
                              child={child}
                              childProgress={subIssueProgress?.get(child.id)}
                              rowProps={subIssueRowProps}
                              customProperties={subIssueCustomProps}
                            />
                          ))}
                        </Fragment>
                      ))}
                    </div>
                  );
                })()}
              </div>
              </IssueContextMenuProvider>
            );
          })()}

          {progressProject && (
            <IssueProgress key={id} wsId={wsId} target={{ projectId: progressProject, issueId: id }} />
          )}
          {!researchScope && breadcrumbProject?.mode === "research" && (
            <IssueProjectConversation wsId={wsId} issue={issue} project={breadcrumbProject} timeline={timeline} />
          )}

      {/* Quick actions — the sidebar's only "do something" block, so it sits
          above every read-only section. Renders
          nothing when the workspace has no active action visible to this
          member. It is NOT filtered by invoke permission: a member can see and
          click an action they cannot run, and the refusal is explained at run
          time rather than by a silently shorter list. */}
      <QuickActionsSection issueId={issue.id} />
      <PluginPanelSection issueId={issue.id} />

      {/* Parent issue — standalone section, only when the issue has a
          parent. Setting a parent is reachable via the issue actions menu;
          this card surfaces an existing parent without occupying sidebar
          space for issues that don't have one. */}
      {parentIssue && (
        <div>
          <button
            type="button"
            className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-2 hover:bg-accent/70 ${parentIssueOpen ? "" : "text-muted-foreground hover:text-foreground"}`}
            onClick={() => setParentIssueOpen(!parentIssueOpen)}
          >
            {t(($) => $.detail.section_parent_issue)}
            <ChevronRight className={`!size-3 shrink-0 stroke-[2.5] text-muted-foreground transition-transform ${parentIssueOpen ? "rotate-90" : ""}`} />
          </button>
          {parentIssueOpen && <div className="pl-2">
            <div className="flex items-center gap-0.5 rounded-md px-2 -mx-2 hover:bg-accent/50 transition-colors group">
              <AppLink
                href={paths.issueDetail(parentIssue.id)}
                className="flex flex-1 min-w-0 items-center gap-1.5 py-1.5 text-caption"
              >
                <StatusIcon
                  status={parentIssue.status}
                  category={issueStatusCategory(parentIssue) ?? undefined}
                  className="h-3.5 w-3.5 shrink-0"
                />
                <span className="text-muted-foreground shrink-0">{parentIssue.identifier}</span>
                <span className="truncate group-hover:text-foreground">{parentIssue.title}</span>
              </AppLink>
              <button
                type="button"
                title={t(($) => $.actions.remove_parent_issue)}
                aria-label={t(($) => $.actions.remove_parent_issue)}
                onClick={() => actions.removeParent()}
                className="shrink-0 rounded p-1 text-muted-foreground opacity-0 transition-opacity hover:bg-accent hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100"
              >
                <Unlink className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>}
        </div>
      )}

      {/* Pull requests — hidden when the workspace disables the PR sidebar
          (or the GitHub master switch is off). Backend data is kept either
          way so re-enabling restores the section instantly. */}
      {githubSettings.prSidebar && (
        <div>
          <button
            type="button"
            className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-2 hover:bg-accent/70 ${pullRequestsOpen ? "" : "text-muted-foreground hover:text-foreground"}`}
            onClick={() => setPullRequestsOpen(!pullRequestsOpen)}
          >
            {t(($) => $.detail.section_pull_requests)}
            <ChevronRight className={`!size-3 shrink-0 stroke-[2.5] text-muted-foreground transition-transform ${pullRequestsOpen ? "rotate-90" : ""}`} />
          </button>
          {pullRequestsOpen && <div className="pl-2"><PullRequestList issueId={id} /></div>}
        </div>
      )}

      {/* Execution log — active runs + collapsed past runs, each carrying its
          own token spend, with the issue total on the section header.
          Self-contained; owns its own collapse state and WS subscriptions.
          Hides itself when there are no runs to show. */}
      <ExecutionLogSection issueId={id} identifier={issue.identifier} />
      {researchScope && (
        <>
          <ProjectComputeActivity wsId={wsId} projectId={researchScope.projectId} />
          {managerChat && (
            <>
              <ProjectManagerProperty wsId={wsId} project={breadcrumbProject} onOpenManager={scrollToEnd} />
              <ProjectManagerMemoryButton wsId={wsId} projectId={researchScope.projectId} />
            </>
          )}
        </>
      )}

      {/* Details — creator and timestamps. Sits below the execution log
          because it is the least-read block in the sidebar: the values
          never change once the issue exists, while the log above it is
          what people actually come here to check. */}
      <div>
        <button
          type="button"
          className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-2 hover:bg-accent/70 ${detailsOpen ? "" : "text-muted-foreground hover:text-foreground"}`}
          onClick={() => setDetailsOpen(!detailsOpen)}
        >
          {t(($) => $.detail.section_details)}
          <ChevronRight className={`!size-3 shrink-0 stroke-[2.5] text-muted-foreground transition-transform ${detailsOpen ? "rotate-90" : ""}`} />
        </button>
        {detailsOpen && <div className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-0.5 pl-2">
          <PropRow label={t(($) => $.detail.prop_created_by)}>
            <ActorAvatar actorType={issue.creator_type} actorId={issue.creator_id} size="sm" enableHoverCard />
            <span className="cursor-pointer truncate">{getActorName(issue.creator_type, issue.creator_id)}</span>
          </PropRow>
          <PropRow label={t(($) => $.detail.prop_created)}>
            <span className="text-muted-foreground">{shortDate(issue.created_at)}</span>
          </PropRow>
          <PropRow label={t(($) => $.detail.prop_updated)}>
            <span className="text-muted-foreground">{shortDate(issue.updated_at)}</span>
          </PropRow>
        </div>}
      </div>

      <div className="px-2">
        <h3 className="mb-2 text-caption font-medium">{t(($) => $.detail.section_subscribers)}</h3>
        {subscriptionControls}
      </div>

      {/* The standalone "Token usage" section that used to sit here is gone:
          it showed the same issue totals the execution-log header now carries,
          minus the cost and minus any way to tell which run spent them. Its
          every field (input / output / cache / run count) lives in the usage
          dialog that header opens. The `/api/issues/:id/usage` endpoint it
          read stays — the CLI's `issue usage` command still uses it. */}

      {/* Metadata — agent-facing free-form KV bag. The values almost
          never mean anything to humans, so the trigger row matches the
          sibling section headers (Pull requests / Details / Parent issue)
          but clicking opens a dialog with the raw JSON instead of expanding
          inline — the payload can be large and pushing the rest of the
          sidebar down was noisy. */}
      {Object.keys(issue.metadata ?? {}).length > 0 && (
        <>
          <button
            type="button"
            className="flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground"
            onClick={() => setMetadataOpen(true)}
          >
            {t(($) => $.detail.section_metadata)}
            <span className="tabular-nums">
              · {Object.keys(issue.metadata ?? {}).length}
            </span>
          </button>
          <Dialog open={metadataOpen} onOpenChange={setMetadataOpen}>
            <DialogContent className="max-w-2xl">
              <DialogHeader>
                <DialogTitle>{t(($) => $.detail.section_metadata)}</DialogTitle>
              </DialogHeader>
              <pre className="max-h-[60vh] overflow-auto rounded-md bg-muted p-3 font-mono text-caption">
                {JSON.stringify(issue.metadata ?? {}, null, 2)}
              </pre>
            </DialogContent>
          </Dialog>
        </>
      )}
    </div>
  );

  const renderItem = (item: Exclude<ConversationItem, { kind: "research" }>): React.ReactElement => {
    if (item.kind === "resolved-thread") {
      return (
        <ResolvedThreadBar
          entry={item.root}
          replies={item.replies}
          onExpand={() => toggleResolvedExpand(item.id, true)}
        />
      );
    }
    if (item.kind === "folded-replies") {
      return (
        <CommentsFoldBar
          replies={item.replies}
          onExpand={() => toggleResolvedExpand(item.rootId, true)}
        />
      );
    }
    if (item.kind === "message") {
      return (
        <CommentMessage
          issueId={id}
          entry={item.entry}
          parent={item.parent}
          hasReplies={item.hasReplies}
          isResolution={item.isResolution}
          isHighlighted={highlightedId === item.id}
          currentUserId={user?.id}
          canModerate={canModerateComments}
          collapseRootId={item.collapseRootId}
          onCollapseThread={collapseThread}
          onJumpToComment={setPendingJumpId}
          onReply={startReply}
          onEdit={editComment}
          onDelete={deleteComment}
          onToggleReaction={handleToggleReaction}
          onCreateSubIssue={openCommentSubIssue}
          onPublishMilestone={milestoneProject ? publishMilestone : undefined}
          onResolveToggle={handleResolveToggle}
        />
      );
    }
    // activity-group
    const containsActivityTarget = !!highlightActivityId && item.entries.some((entry) => entry.id === highlightActivityId);
    const landingActivity = containsActivityTarget && consumedHighlightId !== highlightActivityId;
    const expanded = landingActivity || (expandedActivityIds.has(item.id)
      ? true
      : collapsedActivityIds.has(item.id)
        ? false
        : containsActivityTarget || item.id === lastActivityGroupId);
    const truncateOlder = item.id === lastActivityGroupId && !containsActivityTarget;
    const showOlder = showOlderActivityIds.has(item.id);
    return (
      <ActivityBlock
        entries={item.entries}
        expanded={expanded}
        onToggle={() => toggleActivityBlock(item.id, expanded)}
        truncateOlder={truncateOlder}
        showOlder={showOlder}
        onToggleShowOlder={() => showOlderActivities(item.id)}
        highlightedId={highlightedId}
        getActorName={getActorName}
        resolveStatusLabel={resolveStatusLabel}
        resolveStatusCategory={resolveStatusCategory}
        resolveStatusColor={resolveStatusColor}
        t={t}
        timeAgo={timeAgo}
      />
    );
  };

  // Breadcrumb shows the single most-direct container, never a fabricated chain.
  // project_id and parent_issue_id are orthogonal (a sub-issue can live in a
  // different project than its parent), so we never render both: parent wins,
  // else project, else nothing. The project is still shown in the properties
  // panel. The workspace name is intentionally absent — "all issues" is a view,
  // not a container.
  const breadcrumbSegments: BreadcrumbSegment[] = parentIssue
    ? [{ href: paths.issueDetail(parentIssue.id), label: parentIssue.identifier }]
    : breadcrumbProject
      ? [
          {
            href: paths.projectDetail(breadcrumbProject.id),
            className: "flex items-center gap-1 min-w-0 max-w-72",
            label: (
              <>
                <ProjectIcon project={breadcrumbProject} size="sm" />
                <span className="min-w-0 truncate @max-[640px]/issue:sr-only">{breadcrumbProject.title}</span>
              </>
            ),
          },
        ]
      : [];

  const headerActions = (
    <>
    <IssueAgentHeaderChip issueId={id} />
    {fileDock.trigger}
    {/* Durable compute jobs on this issue and its sub-issues, with a
        popover listing them; self-hides when there are none. */}
    <ComputePopover wsId={wsId} scope={{ issueId: issue.id }} />
    {/* Thread navigator. Leftmost of the action buttons because it
        navigates the document, while everything to its right acts on
        the issue. Hidden on mobile with the rail: the panel would work
        there, but it needs a sheet rather than a popover to be usable
        one-handed, which is its own change. */}
    {!isMobile && (
      <ThreadNavPanel
        threads={minimapThreads}
        onJump={setPendingJumpId}
        onHoverThread={setThreadNavHoverId}
        open={threadNavOpen}
        pinned={threadNavPinned}
        onOpenChange={handleThreadNavOpenChange}
      />
    )}
    {onDone && !issueBehavesAsAny(issue, ["done", "cancelled"]) && (
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              onClick={() => { handleUpdateField({ status: "done" }); onDone?.(); }}
            >
              <CircleCheck />
            </Button>
          }
        />
        <TooltipContent side="bottom">{t(($) => $.detail.mark_done_tooltip)}</TooltipContent>
      </Tooltip>
    )}
    {onDone && issueBehavesAs(issue, "done") && (
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              onClick={() => { onDone(); }}
            >
              <Archive />
            </Button>
          }
        />
        <TooltipContent side="bottom">{t(($) => $.detail.archive_tooltip)}</TooltipContent>
      </Tooltip>
    )}
    </>
  );

  const pinnedActions = (
    <>
    <IssueActionsDropdown
      issue={issue}
      align="end"
      extraItem={progressProject ? (
        <DropdownMenuItem onClick={() => setPickerIssue(id)}>
          <Link2 aria-hidden />
          {projects(($) => $.tree.progress.link_issue)}
        </DropdownMenuItem>
      ) : undefined}
      // When a parent passes `onDelete`, we detect deletion via effect
      // above and skip navigation. Otherwise the modal takes us back
      // to the list we came from, falling back to all issues.
      onDeletedFallbackPath={onDelete ? undefined : paths.issues()}
      trigger={
        <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.detail.issue_menu)} className="text-muted-foreground pointer-coarse:size-10">
          <MoreHorizontal />
        </Button>
      }
    />
    {!showDetails && toggleDetails}
    {progressProject && pickerIssue === id && (
      <IssueProgressPicker wsId={wsId} target={{ projectId: progressProject, issueId: id }}
        open onOpenChange={(open) => { if (!open) setPickerIssue(undefined); }} />
    )}
    </>
  );

  const detailContent = (
    // Hosts the one image viewer this issue's images page through — see
    // ImageSequenceProvider. Wraps the whole column so the description
    // editor's images and the timeline's images share one sequence.
    <CurrentIssueRenderContextProvider value={currentIssueRenderContext}>
    <ResearchProjectRenderContextProvider projectId={issue?.project_id}>
    <ImageSequenceProvider items={imageSequence}>
    <div className="@container/issue relative flex h-full min-w-0 flex-1 flex-col">
        {/* In-page find bar — floats over the top-right of the content column
            (below the breadcrumb header), outside the scroll container so it
            stays put while the timeline scrolls and its own text isn't walked.
            z-30: must beat every sticky affordance pinned at the timeline's
            top-0 (comment headers z-10, resolve collapse bars z-20) — at equal
            z the later-in-DOM sticky bar paints over the find bar and orphans
            its close button (MUL-4414). On desktop it also steps inside the
            thread rail's right-edge strip, so an open find bar can't cover
            the topmost ticks. */}
        {find.open && (
          <FindBar
            find={find}
            className={cn("absolute z-30", activityOnly || researchTarget ? "top-2" : "top-14", isMobile ? "right-4" : "right-10")}
          />
        )}
        {/* The project pane already names this conversation, so the issue adds
            only its link and controls to the pane's own bar. */}
        {researchTarget?.actionsContainer && createPortal(
          <>
            <AppLink
              href={paths.issueDetail(issue.id)}
              aria-label={projects(($) => researchTarget.nodeId ? $.tree.inspector.open_issue : $.manager.open_log)}
              title={issue.title}
              className="flex shrink-0 items-center gap-1 px-1 text-caption text-muted-foreground hover:text-foreground hover:underline"
            >
              {issue.identifier}<ArrowUpRight aria-hidden className="size-3.5" />
            </AppLink>
            {headerActions}
            {pinnedActions}
          </>,
          researchTarget.actionsContainer,
        )}
        {!activityOnly && !researchTarget && (
        <BreadcrumbHeader
          leading={leadingAction}
          segments={breadcrumbSegments}
          leaf={
            <AppLink
              href={paths.issueDetail(issue.id)}
              className="flex min-w-0 transition-opacity hover:opacity-80"
            >
              <span className="truncate font-medium text-foreground">
                {researchScope && !researchScope.nodeId
                  ? `${projects(($) => $.tree.conversation.main_title)} · ${issue.identifier}`
                  : `${issue.identifier} ${issue.title}`}
              </span>
            </AppLink>
          }
          actions={headerActions}
          pinnedActions={pinnedActions}
        />
        )}

        {/* A project's activity pane has no side panel, so its runs dock above
            the conversation. */}
        {activityOnly && (
          <div className="max-h-[40%] shrink-0 space-y-3 overflow-y-auto border-b px-3 py-2">
            <div className="flex justify-end">{fileDock.trigger}</div>
            <ExecutionLogSection issueId={id} identifier={issue.identifier} />
            {issue.project_id && <ProjectComputeActivity wsId={wsId} projectId={issue.project_id} />}
            {subscriptionControls}
          </div>
        )}

        <div className="relative flex min-h-0 flex-1 flex-col">
          {/* scrollbar-gutter both-edges: a classic (space-taking) scrollbar
              carves ~11px off the right side only. Mirroring it keeps the
              column centered (MUL-4404). */}
          <div
            ref={attachScrollContainer}
            data-tab-scroll-root={scrollContainerKey}
            // Embedded beside a project chat, which is the live log there.
            role={activityOnly ? "region" : "log"}
            aria-label={t(($) => $.detail.activity_section)}
            className="min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]"
          >
            <div className={cn(CONVERSATION_COLUMN, "py-4")}>
              {researchScope && [researchHistory.research.history, researchHistory.issue.history].map((source, index) =>
                source.isError && (
                  <Button key={index} variant="outline" size="sm" onClick={() => void source.refetch()}>
                    {projects(($) => $.tree.conversation.load_error)} {projects(($) => $.tree.retry)}
                  </Button>
                ))}
              {timelineLoading && items.length === 0 ? (
                <TimelineSkeleton />
              ) : (
                <>
                  {renderStart > 0 && (
                    <ShowEarlierBar hiddenMessages={hiddenMessageCount} onClick={showEarlier} />
                  )}
                  {canLoadPrevious && (
                    <LoadPreviousBar status={previousStatus} onClick={revealPrevious} />
                  )}
                  <ol className="space-y-5">
                    {/* With the panel closed, the description opens the
                        conversation as the creator's first message. */}
                    {!activityOnly && !sidebarOpen && renderStart === 0 && !hasPrevious && issue.description?.trim() && (
                      <li className="rounded-lg border bg-card/30 px-3.5 py-2.5">
                        <div className="mb-1 flex items-center gap-2">
                          <ActorAvatar actorType={issue.creator_type} actorId={issue.creator_id} size="sm" enableHoverCard />
                          <span className="truncate text-body font-medium">{getActorName(issue.creator_type, issue.creator_id)}</span>
                          <span className="shrink-0 text-caption text-muted-foreground">{timeAgo(issue.created_at)}</span>
                        </div>
                        <ReadonlyContent content={issue.description} attachments={issueAttachments} />
                      </li>
                    )}
                    {!timelineLoading && (
                      <CommentMessage.Arrivals
                        key={`${wsId}:${id}:${researchScope?.nodeId ?? isResearchChat}:${activityOnly}`}
                        timeline={timeline}
                        findRow={findRow}
                      />
                    )}
                    {renderedItems.map((item) => item.kind === "research" ? (
                      <ProjectChatMessage key={item.id} rowId={item.id} message={item.row.message} tree={researchTree} />
                    ) : (
                      // `comment-<id>` is the target of `#comment-…` links.
                      <li
                        key={`${item.kind}:${item.id}`}
                        id={item.kind === "message" || item.kind === "resolved-thread" ? `comment-${item.id}` : undefined}
                        data-conversation-row={item.id}
                      >
                        {renderItem(item)}
                      </li>
                    ))}
                    <LiveIssueRuns issueId={id} wsId={wsId} />
                  </ol>
                </>
              )}
            </div>
          </div>

          {!atEnd && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="absolute bottom-3 left-1/2 z-10 -translate-x-1/2 rounded-full shadow-sm"
              onClick={scrollToEnd}
            >
              <ArrowDown aria-hidden />
              {t(($) => $.detail.jump_to_latest)}
            </Button>
          )}

          {/* Thread quick-jump rail — rides the scroll container's right edge,
              next to the scrollbar, where the pointer already is while
              scrolling (MUL-4522). right-3 clears a classic scrollbar's ~11px
              gutter and, with overlay scrollbars, lands the rail on the
              column's padding. Hidden on mobile: no hover, and the gutter is
              too tight. */}
          {!isMobile && (
            <ThreadMinimap
              threads={minimapThreads}
              scrollContainerEl={scrollContainerEl}
              onJump={setPendingJumpId}
              highlightedThreadId={threadNavHoverId}
              className="absolute inset-y-0 right-3"
            />
          )}
        </div>

        {/* Docked composer. Below `md` its send button would sit under the
            chat launcher, so the dock ends above that corner. */}
        <div className="shrink-0 border-t pt-3 pb-4 max-md:pb-chat-launcher">
          <div ref={composerRef} className={CONVERSATION_COLUMN}>
            <div className="mb-3 empty:hidden"><LocalDirectoryHint projectId={issue.project_id} /></div>
            {/* key={id}: web's /issues/[id] route doesn't remount on
                issueId change, so without an explicit key the editor
                keeps the previous issue's in-memory content and the
                next keystroke would flush it into the new issue's
                draft key. */}
            {!awaitingTarget && (
              <CommentInput key={id} ref={commentInputRef} issueId={id} onReply={submitReply} onSubmit={submitComment} onAccepted={scrollToEnd} />
            )}
          </div>
        </div>
      </div>
    </ImageSequenceProvider>
    </ResearchProjectRenderContextProvider>
    </CurrentIssueRenderContextProvider>
  );

  if (activityOnly) return <FileDockLayout fileDock={fileDock}>{detailContent}</FileDockLayout>;

  // Keep the conversation mounted when resizing the Inbox or rotating a tablet.
  return (
    <>
    {/* Measure the full issue pane even while Pin and Details trade space. */}
    <div ref={setPane} data-file-dock-container className="@container/dock flex min-h-0 min-w-0 flex-1">
    <ResizablePanelGroup
      orientation="horizontal"
      className={cn(
        "flex-1 min-h-0",
        isMobile && "[&>[data-right-sidebar-panel]]:hidden! [&>[data-separator]]:hidden!",
      )}
      data-issue-pin={fileDock.visible ? "open" : fileDock.exiting ? "closing" : undefined}
      elementRef={groupRef}
      defaultLayout={defaultLayout}
      onLayoutChange={onLayoutChange}
      onLayoutChanged={isMobile ? undefined : onLayoutChanged}
    >
      <ResizablePanel id="content" minSize="40%">
        <FileDockLayout fileDock={fileDock} withinContainer>{detailContent}</FileDockLayout>
      </ResizablePanel>
      <ResizableHandle disabled={fileDock.visible || fileDock.exiting} />
      <ResizablePanel
        id="sidebar"
        {...rightSidebarPanelMotionProps}
        data-right-sidebar-motion={desktopSidebarMotionEnabled ? "enabled" : undefined}
        // Changing the default re-registers the panel and loses its pre-collapse width.
        defaultSize={defaultSidebarOpen ? 360 : 0}
        minSize={300}
        maxSize="45%"
        collapsible
        groupResizeBehavior="preserve-pixel-size"
        panelRef={sidebarRef}
        inert={fileDock.visible || fileDock.exiting}
        onResize={(size) => {
          if (isMobile || (pane && pane.clientWidth < 900)) return;
          // Pin changes the rendered size, but the panel's imperative layout
          // retains the chosen desktop width for restoration after rotation.
          const logicalSize = sidebarRef.current?.getSize();
          desktopWidth.current = pane && logicalSize
            ? pane.clientWidth * logicalSize.asPercentage / 100
            : size.inPixels;
          if (!fileDock.visible && !fileDock.exiting) handleDesktopSidebarResize(size);
        }}
        onTransitionEnd={onTransitionEnd}
      >
        <AnimatedRightSidebar open={desktopSidebarVisualOpen} motionEnabled={desktopSidebarMotionEnabled}>
          {!isMobile && sidebarContent}
        </AnimatedRightSidebar>
      </ResizablePanel>
    </ResizablePanelGroup>
    </div>
    {isMobile && (
      <Sheet open={mobileSidebarOpen} onOpenChange={setMobileSidebarOpen}>
        <SheetContent side="right" showCloseButton={false} className="overflow-y-auto p-0 data-[side=right]:w-[min(92vw,420px)] data-[side=right]:sm:max-w-[420px]">
          <div className="p-4">{sidebarContent}</div>
        </SheetContent>
      </Sheet>
    )}
    </>
  );
}
