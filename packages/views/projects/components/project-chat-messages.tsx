"use client";

import { useMemo, useState, type ReactNode } from "react";
import type { TimelineHistoryStatus } from "@multica/core/issues/timeline-history";
import type { TimelineEntry } from "@multica/core/types";
import type { NodeMessage, PropositionTree } from "@multica/core/api/schemas";
import { useActorName } from "@multica/core/workspace/hooks";
import { cn } from "@multica/ui/lib/utils";
import { Bot, CornerDownRight } from "lucide-react";
import { ChatUserBubble, MessageCopyButton } from "../../chat/components/chat-message-parts";
import { useT } from "../../i18n";
import { AttachmentList } from "../../issues/components/comment-card";
import { LoadPreviousBar } from "../../issues/components/load-previous-bar";
import { earlierWindowStart, timelineWindowStart } from "../../issues/components/timeline-window";
import { AppLink } from "../../navigation";
import { Button } from "@multica/ui/components/ui/button";
import { RichContent } from "../../rich-content";

type ChatMessage = Pick<NodeMessage, "id" | "role" | "content" | "created_at"> &
  Partial<Pick<NodeMessage, "actor_user_id" | "source_node_id" | "node_id" | "tag" | "synced_to_main" | "attachments">> & {
    comment?: TimelineEntry;
    parent?: TimelineEntry;
  };

export type ChatIssue = {
  href: string;
  identifier: string;
  timeline: TimelineEntry[];
  /** Present while older comments remain on the server. */
  history?: { status: TimelineHistoryStatus; load: () => Promise<unknown> };
  replyAction?: (comment: TimelineEntry) => ReactNode;
  replyEditor?: (comment: TimelineEntry) => ReactNode;
};

// A comment is a message in the conversation, with the original issue as
// its backing record. Reading, reconnecting and editing never send a steer.
function conversation(messages: NodeMessage[], timeline?: TimelineEntry[]): ChatMessage[] {
  if (!timeline) return messages;
  const comments = new Map<string, TimelineEntry>();
  for (const entry of timeline) {
    if (entry.type === "comment") comments.set(entry.id, entry);
  }
  const rows: ChatMessage[] = messages.slice();
  for (const comment of comments.values()) {
    rows.push({
      id: "comment:" + comment.id,
      role: comment.actor_type === "agent" ? "agent" : comment.actor_type === "member" ? "user" : "system",
      content: comment.content ?? "",
      created_at: comment.created_at,
      comment,
      parent: comment.parent_id ? comments.get(comment.parent_id) : undefined,
    });
  }
  return rows.sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at) || a.id.localeCompare(b.id));
}

export function ProjectChatMessages({ messages, tree, issue, children }: {
  messages: NodeMessage[];
  tree?: PropositionTree;
  issue?: ChatIssue;
  children?: ReactNode;
}) {
  const { t } = useT("issues");
  const [anchor, setAnchor] = useState<string>();
  const rows = useMemo(() => conversation(messages, issue?.timeline), [messages, issue?.timeline]);
  const start = timelineWindowStart(rows, anchor);
  return (
    <>
      {start > 0 && (
        <Button variant="outline" size="sm" onClick={() => setAnchor(rows[earlierWindowStart(start)]?.id)}>
          {t(($) => $.detail.timeline_show_earlier_activity)}
        </Button>
      )}
      {start === 0 && issue?.history && (
        <LoadPreviousBar status={issue.history.status} onClick={() => {
          // Pin what is on screen so the new page does not fold it away.
          setAnchor(rows[0]?.id);
          void issue.history?.load();
        }} />
      )}
      <ol className="space-y-5">
        {rows.slice(start).map((message) => <ProjectChatMessage key={message.id} message={message} tree={tree} issue={issue} />)}
        {children}
      </ol>
    </>
  );
}

export function ProjectChatMessage({ message, tree, issue, children, rowId }: {
  message: ChatMessage; tree?: PropositionTree; issue?: ChatIssue; children?: ReactNode; rowId?: string;
}) {
  const { t, i18n } = useT("projects");
  const { getActorName } = useActorName();
  const { comment, parent } = message;
  const attachments = comment?.attachments ?? message.attachments;

  function author() {
    if (comment && message.role !== "system") return getActorName(comment.actor_type, comment.actor_id);
    if (message.source_node_id) {
      const source = tree?.nodes.find((record) => record.id === message.source_node_id);
      if (message.tag === "child_conclusion" && source) {
        return `${t(($) => $.tree.conversation.progress)} · ${source.title}`;
      }
      return t(($) => $.tree.inspector.synced_from, { title: source?.title ?? message.source_node_id });
    }
    if (message.role === "user") {
      return message.actor_user_id ? getActorName("member", message.actor_user_id) : t(($) => $.tree.conversation.member);
    }
    if (message.role === "agent") {
      return message.node_id ? t(($) => $.tree.conversation.node_agent) : t(($) => $.tree.conversation.main_title);
    }
    return t(($) => $.tree.conversation.progress);
  }

  const user = message.role === "user";
  const time = new Date(message.created_at);
  const row = (
    <>
      <div className={cn("mb-1 flex items-center gap-1.5 text-caption font-medium text-muted-foreground", user && "justify-end")}>
        {message.role === "agent" && <Bot aria-hidden className="size-4 shrink-0 text-info" />}
        <span className="min-w-0">{author()}</span>
        <time dateTime={message.created_at} className="shrink-0 font-normal" title={time.toLocaleString(i18n.language)}>
          {time.toLocaleTimeString(i18n.language, { hour: "2-digit", minute: "2-digit" })}
        </time>
        {comment && issue && (
          <AppLink className="font-normal hover:underline" href={`${issue.href}#comment-${comment.id}`}>
            {issue.identifier}
          </AppLink>
        )}
      </div>
      {parent && issue && (
        <AppLink href={`${issue.href}#comment-${parent.id}`} className="mb-1 flex items-center gap-1 text-caption text-muted-foreground hover:underline">
          <CornerDownRight aria-hidden className="size-3 shrink-0" />
          <span className="truncate">{getActorName(parent.actor_type, parent.actor_id)} · {parent.content?.slice(0, 120)}</span>
        </AppLink>
      )}
      <RichContent density="compact" phase="settled" className="leading-relaxed" content={message.content} attachments={attachments} />
      <AttachmentList attachments={attachments} content={message.content} />
      {message.node_id && message.synced_to_main && (
        <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.tree.inspector.synced)}</p>
      )}
      {message.role === "agent" && <MessageCopyButton getText={() => message.content} />}
      {comment && issue?.replyAction?.(comment)}
      {children}
    </>
  );
  return (
    <li data-conversation-row={rowId} data-message-role={message.role} className={cn("min-w-0 [overflow-wrap:anywhere]",
      message.role === "system" && "border-l-2 pl-3 text-muted-foreground",
    )}>
      {user ? <ChatUserBubble>{row}</ChatUserBubble> : row}
      {comment && issue?.replyEditor?.(comment)}
    </li>
  );
}
