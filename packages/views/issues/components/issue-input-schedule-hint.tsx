"use client";

import { Clock3 } from "lucide-react";
import { useIssueTriggerPreview } from "../hooks/use-issue-trigger-preview";
import { useT } from "../../i18n";
import { scheduledInputTime } from "./scheduled-input-time";

export function hasInputSchedule(content: string): boolean {
  return content.includes("mention://agent/") && /#(?:\+|@|\d{4}-)/.test(content);
}

export function IssueInputScheduleHint({ content, persisted = false }: { content: string; persisted?: boolean }) {
  const { t } = useT("issues");
  const enabled = hasInputSchedule(content);
  const preview = useIssueTriggerPreview({ isCreate: true, description: content, enabled: enabled && !persisted });
  if (!enabled) return null;
  if (persisted) return <p className="text-caption text-muted-foreground">{t(($) => $.comment.schedule_saved_hint)}</p>;
  if (preview.scheduleError) return <p role="alert" className="text-caption text-destructive">{preview.scheduleError}</p>;
  return (
    <div className="space-y-1 text-caption text-muted-foreground" role="status">
      {preview.triggers.map((trigger) => {
        const time = scheduledInputTime(trigger.run_at);
        if (!time) return null;
        return <div key={trigger.agent_id} className="flex items-center gap-1.5">
          <Clock3 className="size-3 shrink-0" aria-hidden="true" />
          <span>{trigger.agent_name} · {t(($) => $.comment.trigger_scheduled_at, { time })}</span>
        </div>;
      })}
      <p>{t(($) => $.comment.schedule_hint)}</p>
    </div>
  );
}
