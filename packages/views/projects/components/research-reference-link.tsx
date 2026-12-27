"use client";

import { BookOpen, FileText, Network } from "lucide-react";
import { INLINE_REFERENCE } from "../../common/inline-chip";
import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectConsensusOptions, projectReportsOptions, projectTreeOptions } from "@multica/core/projects/queries";
import type { ResearchReference } from "@multica/ui/markdown";
import { AppLink } from "../../navigation";
import { resolveTreeNode, treeNodeHref } from "./tree-node-link";
import { useResearchProjectRenderContext } from "../research-project-render-context";

/** URL value of the Reports tab's `report` parameter, e.g. `status-3`. */
export function reportParam(kind: "status" | "final", version: number): string {
  return `${kind}-${version}`;
}

/** Inverse of `reportParam`; null for anything that is not an exact report. */
export function parseReportParam(value: string | null): { kind: "status" | "final"; version: number } | null {
  const match = value?.match(/^(status|final)-([1-9]\d{0,8})$/);
  if (!match?.[1] || !match[2]) return null;
  return { kind: match[1] === "final" ? "final" : "status", version: Number(match[2]) };
}

/**
 * A consensus entry id, or its 8-character prefix, matched against the
 * project's entries. A prefix that names more than one entry is ambiguous and
 * resolves to nothing rather than to the first hit.
 */
export function matchConsensusEntity<T extends { id: string }>(entities: readonly T[], id: string): T | null {
  const needle = id.toLowerCase();
  if (needle.length > 8) return entities.find((entity) => entity.id.toLowerCase() === needle) ?? null;
  const hits = entities.filter((entity) => entity.id.toLowerCase().startsWith(needle));
  return hits.length === 1 ? (hits[0] ?? null) : null;
}

/**
 * Renders a plain-text research reference as a link to the exact record, or as
 * the author's original text when it cannot be resolved: outside a project,
 * while loading, not found, ambiguous, or not readable by this viewer. A miss
 * never names or hints at the record behind it.
 */
export function ResearchReferenceLink({ reference, label }: { reference: ResearchReference; label: ReactNode }) {
  const projectId = useResearchProjectRenderContext();
  if (!projectId) return <>{label}</>;
  if (reference.kind === "node") {
    return <NodeReferenceLink projectId={projectId} id={reference.id} label={label} />;
  }
  return reference.kind === "consensus" ? (
    <ConsensusReferenceLink projectId={projectId} id={reference.id} label={label} />
  ) : (
    <ReportReferenceLink projectId={projectId} kind={reference.reportKind} version={reference.version} label={label} />
  );
}

function NodeReferenceLink({ projectId, id, label }: { projectId: string; id: string; label: ReactNode }) {
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { data, isError } = useQuery(projectTreeOptions(wsId, projectId));
  const node = resolveTreeNode(data, wsId, projectId, id);
  if (isError || !node) return <>{label}</>;
  return (
    <ReferenceAnchor href={treeNodeHref(paths.projectDetail(projectId), node.id)} title={node.title} kind="node">
      {label}
    </ReferenceAnchor>
  );
}

function ConsensusReferenceLink({ projectId, id, label }: { projectId: string; id: string; label: ReactNode }) {
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { data } = useQuery(projectConsensusOptions(wsId, projectId));
  const entity = data ? matchConsensusEntity(data.entities, id) : null;
  if (!entity || entity.project_id !== projectId || entity.workspace_id !== wsId) return <>{label}</>;
  const href = `${paths.projectDetail(projectId)}?view=consensus&entity=${encodeURIComponent(entity.id)}`;
  return (
    <ReferenceAnchor href={href} title={entity.title} kind="consensus">
      {label}
    </ReferenceAnchor>
  );
}

function ReportReferenceLink({
  projectId,
  kind,
  version,
  label,
}: {
  projectId: string;
  kind: "status" | "final";
  version: number;
  label: ReactNode;
}) {
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { data } = useQuery(projectReportsOptions(wsId, projectId));
  const report = data?.reports.find((item) => item.kind === kind && item.version === version);
  if (!report) return <>{label}</>;
  const href = `${paths.projectDetail(projectId)}?view=reports&report=${reportParam(kind, version)}`;
  return (
    <ReferenceAnchor href={href} title={report.title} kind="report">
      {label}
    </ReferenceAnchor>
  );
}

function ReferenceAnchor({
  href,
  title,
  kind,
  children,
}: {
  href: string;
  title: string;
  kind: ResearchReference["kind"];
  children: ReactNode;
}) {
  const Icon = kind === "consensus" ? BookOpen : kind === "node" ? Network : FileText;
  // Shield surrounding click handlers (e.g. collapsed-comment expanders), the
  // same way issue and project mention chips do.
  return (
    <span className="inline" onClick={(e) => e.stopPropagation()}>
      <AppLink href={href} title={title || undefined} data-research-reference={kind} className={INLINE_REFERENCE}>
        <Icon aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 truncate text-foreground">{children}</span>
      </AppLink>
    </span>
  );
}
