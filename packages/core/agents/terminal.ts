import { useMutation } from "@tanstack/react-query";
import { api } from "../api";

// Tickets are transient, single-use capabilities. Mint on explicit connection
// attempts rather than caching them as task data or retrying the mutation.
export function useTaskTerminalTicket(taskId: string) {
  return useMutation({
    mutationKey: ["task-terminal-ticket", taskId],
    mutationFn: (readOnly: boolean) => api.createTaskTerminalTicket(taskId, readOnly),
    retry: false,
    gcTime: 0,
  });
}

export function useSendTaskInput(taskId: string) {
  return useMutation({
    mutationFn: (content: string) => api.sendTaskInput(taskId, content),
    retry: false,
    // Send immediately so an offline submission cannot arrive much later.
    networkMode: "always",
  });
}
