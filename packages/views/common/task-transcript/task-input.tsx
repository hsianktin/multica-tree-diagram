"use client";

import { useState, type FormEvent } from "react";
import { useSendTaskInput } from "@multica/core/agents";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function TaskInput({ taskId }: { taskId: string }) {
  const { t } = useT("agents");
  const { mutateAsync, isPending } = useSendTaskInput(taskId);
  const [input, setInput] = useState("");
  const [feedback, setFeedback] = useState<"queued" | "unconfirmed">();

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isPending || !input.trim()) return;
    setFeedback(undefined);
    try {
      const { id } = await mutateAsync(input);
      if (id) {
        setInput("");
        setFeedback("queued");
        return;
      }
    } catch {
      // The gateway may disconnect after the API accepted the input.
    }
    setFeedback("unconfirmed");
  }

  return (
    <form className="shrink-0 space-y-1 border-b px-4 py-2" onSubmit={submit}>
      <div className="flex items-center gap-2">
        <input
          className="min-w-0 flex-1 rounded-md border bg-background px-2 py-1 text-body"
          aria-label={t(($) => $.transcript.run_input)}
          placeholder={t(($) => $.transcript.run_input)}
          value={input}
          onChange={(event) => setInput(event.target.value)}
          disabled={isPending}
        />
        <Button type="submit" size="sm" disabled={isPending || !input.trim()}>
          {t(($) => $.transcript.run_input_send)}
        </Button>
      </div>
      {feedback && (
        <p role="status" className="text-caption text-muted-foreground">
          {feedback === "queued"
            ? t(($) => $.transcript.run_input_queued)
            : t(($) => $.transcript.run_input_unconfirmed)}
        </p>
      )}
    </form>
  );
}
