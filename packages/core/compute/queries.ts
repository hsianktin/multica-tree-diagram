import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { ComputeScope } from "./types";

function scopeKey(scope: ComputeScope): string {
  if (scope.issueId) return `issue:${scope.issueId}`;
  if (scope.projectId) return `project:${scope.projectId}`;
  return "all";
}

export const computeKeys = {
  all: (wsId: string) => ["compute", wsId] as const,
  list: (wsId: string, scope: ComputeScope = {}) =>
    [...computeKeys.all(wsId), "list", scopeKey(scope), ...(scope.activeOnly ? ["active"] : [])] as const,
};

// Daemons push snapshots every few seconds while jobs run and the server
// broadcasts compute:updated, which invalidates these keys. The interval
// is a backstop for a dropped socket, not the update path.
export function computeListOptions(wsId: string, scope: ComputeScope = {}) {
  return queryOptions({
    queryKey: computeKeys.list(wsId, scope),
    queryFn: () => api.listCompute(scope),
    staleTime: 5 * 1000,
    refetchInterval: 30 * 1000,
  });
}
