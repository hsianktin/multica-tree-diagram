import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import { projectKeys } from "./queries";

export const projectTelemetryBillingKeys = {
  all: (wsId: string) => [...projectKeys.all(wsId), "telemetry-billing"] as const,
  detail: (wsId: string, projectId: string) => [...projectTelemetryBillingKeys.all(wsId), projectId] as const,
};

export function projectTelemetryBillingOptions(wsId: string, projectId: string) {
  return queryOptions({
    queryKey: projectTelemetryBillingKeys.detail(wsId, projectId),
    queryFn: ({ signal }) => api.getProjectTelemetryBilling(wsId, projectId, signal),
    // Slot reservations and the rolling window can change without a new span.
    refetchInterval: 30 * 1000,
    retry: false,
  });
}
