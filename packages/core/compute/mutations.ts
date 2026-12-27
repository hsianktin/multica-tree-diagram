import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { computeKeys } from "./queries";

// Cancelling is not optimistic: the request is queued for the daemon and the
// job only stops when the daemon reports it, so the row shows "cancelling"
// from the server's cancel_pending flag until then.
export function useCancelComputeJob(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (jobId: string) => api.cancelComputeJob(jobId),
    onSettled: () => qc.invalidateQueries({ queryKey: computeKeys.all(wsId) }),
  });
}
