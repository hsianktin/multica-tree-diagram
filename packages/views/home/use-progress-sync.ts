import { useCallback, useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWSEvent, useWSReconnect } from "@multica/core/realtime";
import { workspaceKeys } from "@multica/core/workspace/queries";

// Several tasks can change together. Refresh the projection once per burst,
// independently of streaming message and Compute updates.
export function useProgressSync(wsId: string) {
  const qc = useQueryClient();
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const refresh = useCallback(() => {
    if (!wsId || timer.current !== null) return;
    timer.current = setTimeout(() => {
      timer.current = null;
      void qc.invalidateQueries({ queryKey: workspaceKeys.progress(wsId) }, { cancelRefetch: false });
    }, 1000);
  }, [qc, wsId]);
  useEffect(
    () => () => {
      if (timer.current !== null) clearTimeout(timer.current);
      timer.current = null;
    },
    [wsId],
  );
  useWSEvent("issue:created", refresh);
  useWSEvent("issue:updated", refresh);
  useWSEvent("issue:deleted", refresh);
  useWSEvent("task:queued", refresh);
  useWSEvent("task:scheduled", refresh);
  useWSEvent("task:dispatch", refresh);
  useWSEvent("task:waiting_local_directory", refresh);
  useWSEvent("task:running", refresh);
  useWSEvent("task:completed", refresh);
  useWSEvent("task:cancelled", refresh);
  useWSEvent("task:failed", refresh);
  // A mention, the viewer's reply and an archived notification all change who is waited for.
  useWSEvent("comment:created", refresh);
  useWSEvent("comment:updated", refresh);
  useWSEvent("comment:deleted", refresh);
  useWSEvent("comment:resolved", refresh);
  useWSEvent("comment:unresolved", refresh);
  useWSEvent("inbox:archived", refresh);
  useWSEvent("inbox:unarchived", refresh);
  useWSEvent("inbox:batch-archived", refresh);
  useWSReconnect(refresh);
}
