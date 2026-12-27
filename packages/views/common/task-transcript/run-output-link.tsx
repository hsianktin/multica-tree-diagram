"use client";

import { lazy, Suspense, useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { taskMessagesOptions } from "@multica/core/chat/queries";
import { useT } from "../../i18n";
import { useIssueRuns } from "../../issues/hooks/use-issue-runs";
import { buildTimeline } from "./build-timeline";
import { redactSecrets } from "./redact";

const AgentTranscriptDialog = lazy(async () => ({
  default: (await import("./agent-transcript-dialog")).AgentTranscriptDialog,
}));

export function RunOutputLink({ issueId, taskId, children }: {
  issueId: string;
  taskId: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const { t } = useT("issues");
  const { tasks, isPending } = useIssueRuns(issueId, open);
  const task = tasks.find((row) => row.id === taskId && row.issue_id === issueId);
  const { data, isLoading } = useQuery({ ...taskMessagesOptions(taskId), enabled: open && !!task });
  const items = useMemo(() => buildTimeline(data ?? []), [data]);
  const output = task?.result && typeof task.result === "object" && "output" in task.result
    && typeof task.result.output === "string" ? task.result.output : "";
  const loading = open && (isPending || isLoading);

  return (
    <>
      <button type="button" className="text-primary underline underline-offset-2" aria-haspopup="dialog"
        aria-busy={loading} onClick={(event) => { event.stopPropagation(); setOpen(true); }}>
        {children}
      </button>
      {open && !loading && !task && (
        <span className="ms-2 text-muted-foreground" role="status">{t(($) => $.execution_log.run_not_found)}</span>
      )}
      {open && !loading && task && (
        <Suspense fallback={null}>
          <AgentTranscriptDialog
            open={open}
            onOpenChange={setOpen}
            task={task}
            items={items}
            agentName=""
            headerSlot={output ? (
              <details open>
                <summary className="cursor-pointer text-body">{t(($) => $.execution_log.full_output)}</summary>
                <pre className="max-h-60 overflow-auto whitespace-pre-wrap text-caption">{redactSecrets(output)}</pre>
              </details>
            ) : undefined}
          />
        </Suspense>
      )}
    </>
  );
}
