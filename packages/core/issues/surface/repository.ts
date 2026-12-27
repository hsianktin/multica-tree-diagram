import type { IssueSurfaceQueryPlan } from "./query-plan";
import {
  projectGanttIssuesOptions,
  projectHomeIssuesOptions,
  workspaceGraphIssuesOptions,
} from "../queries";

/**
 * Issue surface repository — resolves a {@link IssueSurfaceQueryPlan} to
 * concrete query options. Every list-shaped mode (table, list, board,
 * swimlane) is served by the server-owned Table query channel. Gantt keeps a
 * scheduled projection, while Graph reuses Project Home's complete project
 * snapshot so dependency edges cannot terminate at an unloaded page.
 */
export function issueSurfaceGanttOptions(
  wsId: string,
  projectId: string,
  plan: IssueSurfaceQueryPlan,
) {
  return projectGanttIssuesOptions(
    wsId,
    projectId,
    plan.queryFilter.assignee_types,
  );
}

/** A dependency graph needs every project issue so edges never terminate at
 * an unloaded page. Reuse the bounded full-project snapshot Project Home owns
 * rather than introducing a second cache key for the same membership. */
export function issueSurfaceGraphOptions(wsId: string, projectId: string) {
  return projectHomeIssuesOptions(wsId, projectId);
}

/** The all-issues Graph: every workspace issue, for the same reason. */
export function issueSurfaceWorkspaceGraphOptions(wsId: string) {
  return workspaceGraphIssuesOptions(wsId);
}
