import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export type CachePredictionScope = { issue?: string; session?: string };

export const cachePredictionKeys = {
  all: (wsId: string) => ["cache-prediction", wsId] as const,
  list: (wsId: string, scope: CachePredictionScope = {}) =>
    [...cachePredictionKeys.all(wsId), scope.issue ?? "", scope.session ?? ""] as const,
};

export function cachePredictionOptions(wsId: string, scope: CachePredictionScope = {}) {
  return queryOptions({
    queryKey: cachePredictionKeys.list(wsId, scope),
    queryFn: () => api.getCachePredictions(scope),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });
}
