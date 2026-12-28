import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { conversationFilePinsKey, issueProgressOptions, projectKeys, restartProjectTreeRead } from "./queries";
import { researchHistoryKeys, restartResearchHistory } from "./research-history-model";
import { projectTelemetryBillingKeys } from "./telemetry-billing";
import { useWorkspaceId } from "../hooks";
import { issueKeys } from "../issues/queries";
import { useRecentContextStore } from "../chat/recent-context-store";
import { clearIssueSurfaceViewState } from "../issues/stores/surface-view-store";
import { issueScopeKey } from "../issues/surface/scope";
import type { PinConversation, ProjectFilePinChange, IssueProgressTarget, NodeMessage, PropositionProofInput, PropositionTree } from "../api/schemas";
import type { Project, CreateProjectRequest, UpdateProjectRequest, ListProjectsResponse } from "../types";

export function useSetIssueProgressFollow(wsId: string, target: IssueProgressTarget) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ sourceId, follow }: { sourceId: string; follow: boolean }) =>
      api.setIssueProgressFollow(target, sourceId, follow),
    onSuccess: () => qc.invalidateQueries({ queryKey: issueProgressOptions(wsId, target).queryKey }),
  });
}

export function usePublishIssueProgressMilestone(wsId: string, target: IssueProgressTarget) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (commentId: string) => api.publishIssueProgressMilestone(target, commentId),
    onSuccess: () => qc.invalidateQueries({ queryKey: projectKeys.issueProgress(wsId, target.projectId) }),
  });
}

export function useEditPropositionReference(wsId: string, projectId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ sourceId, targetId, remove }: { sourceId: string; targetId: string; remove: boolean }) =>
      api.editPropositionReference(projectId, sourceId, targetId, remove),
    onSettled: () => restartProjectTreeRead(qc, wsId, projectId),
  });
}

export function useChangeConversationFilePin(wsId: string, conversation: PinConversation) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (change: ProjectFilePinChange) => api.changeConversationFilePin(conversation, change),
    onSuccess: () => qc.invalidateQueries({ queryKey: conversationFilePinsKey(wsId, conversation) }),
  });
}

export function useSaveProjectFile(wsId: string, id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ path, base, text }: { path: string; base: string; text: string }) =>
      api.saveProjectFile(id, path, base, text),
    gcTime: 0,
    onSettled: async (_, __, { path }) => {
      const folder = path.slice(0, Math.max(0, path.lastIndexOf("/")));
      await Promise.all([projectKeys.files(wsId, id, folder), projectKeys.fileContent(wsId, id, path)].map((queryKey) =>
        qc.invalidateQueries({ queryKey }),
      ));
    },
  });
}

export function useAttachProjectFile(wsId: string, id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ path, issue }: { path: string; issue: string }) => api.attachProjectFile(id, path, issue),
    onSuccess: () => qc.invalidateQueries({ queryKey: projectKeys.files(wsId, id, "") }),
  });
}

export function useDownloadProjectFile(projectId: string) {
  return useMutation({
    mutationFn: (path: string) => api.getProjectFile(projectId, path),
    gcTime: 0,
  });
}

export function useProjectReportChange(wsId: string, projectId: string) {
  const qc = useQueryClient();
  const queryKey = projectKeys.reports(wsId, projectId);
  return useMutation({
    mutationFn: (change: { hours: number } | { kind: "status" | "final"; base_version: number }) =>
      api.projectReports(projectId, change),
    onSuccess: async (timeline) => {
      await qc.cancelQueries({ queryKey, exact: true });
      qc.setQueryData(queryKey, timeline);
    },
    onError: () => qc.invalidateQueries({ queryKey, exact: true }),
  });
}

export function useSteerProject(wsId: string, projectId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ nodeId, messageId, content, attachmentIds }: { nodeId: string | null; messageId: string; content: string; attachmentIds?: string[] }) =>
      api.steerProject(wsId, projectId, nodeId, messageId, content, attachmentIds),
    onSuccess: async (message, { nodeId }) => {
      const queryKey = projectKeys.messages(wsId, projectId, nodeId);
      await qc.cancelQueries({ queryKey, exact: true });
      qc.setQueryData<NodeMessage[]>(queryKey, (history) =>
        history && !history.some((row) => row.id === message.id) ? [...history, message] : history,
      );
      void qc.invalidateQueries({ queryKey, exact: true });
      await restartResearchHistory(qc, researchHistoryKeys.research(wsId, projectId, nodeId));
    },
  });
}

export function useSavePropositionProof(wsId: string, projectId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ nodeId, baseRevision, input }: { nodeId: string; baseRevision: number; input: PropositionProofInput }) =>
      api.savePropositionProof(projectId, nodeId, baseRevision, input),
    onSettled: () => qc.invalidateQueries({ queryKey: projectKeys.tree(wsId, projectId), exact: true }),
  });
}

export function useUpdatePropositionSummary(wsId: string, projectId: string) {
  const qc = useQueryClient();
  const queryKey = projectKeys.tree(wsId, projectId);
  return useMutation({
    mutationFn: ({ nodeId, summary, base }: { nodeId: string; summary: string; base: string }) =>
      api.updatePropositionSummary(wsId, projectId, nodeId, summary, base),
    onSuccess: async (saved, { base }) => {
      await qc.cancelQueries({ queryKey, exact: true });
      qc.setQueryData<PropositionTree>(queryKey, (tree) => tree && ({
        ...tree,
        nodes: tree.nodes.map((node) => node.id === saved.id && node.summary === base ? { ...node, ...saved } : node),
      }));
    },
    onSettled: () => qc.invalidateQueries({ queryKey, exact: true }),
  });
}

export function useCreatePropositionNode(wsId: string, projectId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: Parameters<typeof api.createPropositionBranch>[3] & { parentId: string } |
      (Parameters<typeof api.createPropositionRoot>[2] & { parentId?: undefined })) =>
      input.parentId !== undefined
        ? api.createPropositionBranch(wsId, projectId, input.parentId, input)
        : api.createPropositionRoot(wsId, projectId, input),
    onSuccess: async ({ node, gate }) => {
      const queryKey = projectKeys.tree(wsId, projectId);
      if (!gate) {
        // Creating the first named root can update the existing placeholder.
        await Promise.all([
          qc.invalidateQueries({ queryKey, exact: true }),
          qc.invalidateQueries({ queryKey: projectKeys.reports(wsId, projectId) }),
        ]);
        return;
      }
      await qc.cancelQueries({ queryKey, exact: true });
      qc.setQueryData<PropositionTree>(queryKey, (tree) => {
        if (!tree || tree.nodes.some((record) => record.id === node.id)) return tree;
        return {
          ...tree,
          nodes: [...tree.nodes, node],
          gates: tree.gates.some((record) => record.id === gate.id) ? tree.gates : [...tree.gates, gate],
          stats: { ...tree.stats, total: tree.stats.total + 1, total_steps: tree.stats.total_steps + node.progress_total },
        };
      });
      void qc.invalidateQueries({ queryKey, exact: true });
    },
    onError: () => {
      void qc.invalidateQueries({ queryKey: projectKeys.tree(wsId, projectId), exact: true });
    },
  });
}

/**
 * Move, merge or demote a Tree node. Not optimistic: the server owns the
 * history rewrite, and the caller focuses the survivor only once the
 * refreshed tree contains it.
 */
export function useReorganizeProjectTree(wsId: string, projectId: string) {
  const qc = useQueryClient();
  const tree = projectKeys.tree(wsId, projectId);
  return useMutation({
    mutationFn: (input: Parameters<typeof api.reorganizeProjectTree>[1]) => api.reorganizeProjectTree(projectId, input),
    onSuccess: async (result) => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: tree, exact: true }),
        qc.invalidateQueries({ queryKey: [...projectKeys.all(wsId), "messages", projectId] }),
        qc.invalidateQueries({ queryKey: projectKeys.consensus(wsId, projectId) }),
        // A demote, or a merge of a linked node, reparents or creates an issue.
        ...(result.issue_id !== null ? [qc.invalidateQueries({ queryKey: issueKeys.all(wsId) })] : []),
      ]);
    },
    // A rejection usually means this client's tree is stale.
    onError: () => qc.invalidateQueries({ queryKey: tree, exact: true }),
  });
}

export function useCreateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: CreateProjectRequest) => api.createProject(data),
    onSuccess: (newProject) => {
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old && !old.projects.some((p) => p.id === newProject.id)
          ? { ...old, projects: [...old.projects, newProject], total: old.total + 1 }
          : old,
      );
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

export function usePreviewProjectMode() {
  return useMutation({
    mutationFn: ({ id, mode }: { id: string; mode: NonNullable<Project["mode"]> }) =>
      api.previewProjectMode(id, mode),
  });
}

export function useUpdateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ id, ...data }: { id: string } & UpdateProjectRequest) =>
      api.updateProject(id, data),
    onMutate: ({ id, ...data }) => {
      if (data.mode !== undefined) return;
      qc.cancelQueries({ queryKey: projectKeys.list(wsId) });
      const prevList = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId));
      const prevDetail = qc.getQueryData<Project>(projectKeys.detail(wsId, id));
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old ? { ...old, projects: old.projects.map((p) => (p.id === id ? { ...p, ...data } : p)) } : old,
      );
      qc.setQueryData<Project>(projectKeys.detail(wsId, id), (old) =>
        old ? { ...old, ...data } : old,
      );
      return { prevList, prevDetail, id };
    },
    onSuccess: async (project, vars) => {
      if (vars.mode === undefined) return;
      const detail = projectKeys.detail(wsId, vars.id);
      const list = projectKeys.list(wsId);
      await Promise.all([detail, list].map((queryKey) => qc.cancelQueries({ queryKey, exact: true })));
      qc.setQueryData<Project>(detail, (old) => old ? { ...old, mode: project.mode } : project);
      qc.setQueryData<ListProjectsResponse>(list, (old) => old && {
        ...old,
        projects: old.projects.map((item) => item.id === project.id ? { ...item, mode: project.mode } : item),
      });
      void qc.invalidateQueries({ queryKey: projectTelemetryBillingKeys.detail(wsId, vars.id) });
      void qc.invalidateQueries({ queryKey: projectKeys.tree(wsId, vars.id) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prevList) qc.setQueryData(projectKeys.list(wsId), ctx.prevList);
      if (ctx?.prevDetail) qc.setQueryData(projectKeys.detail(wsId, ctx.id), ctx.prevDetail);
    },
    onSettled: (_data, _err, vars) => {
      qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, vars.id) });
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

export function useDeleteProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.deleteProject(id),
    onMutate: async (id) => {
      await qc.cancelQueries({ queryKey: projectKeys.list(wsId) });
      const prevList = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId));
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old ? { ...old, projects: old.projects.filter((p) => p.id !== id), total: old.total - 1 } : old,
      );
      qc.removeQueries({ queryKey: projectKeys.detail(wsId, id) });
      return { prevList };
    },
    onError: (_err, _id, ctx) => {
      if (ctx?.prevList) qc.setQueryData(projectKeys.list(wsId), ctx.prevList);
    },
    onSuccess: (_data, id) => {
      useRecentContextStore.getState().forgetContext(wsId, { type: "project", id });
      clearIssueSurfaceViewState(issueScopeKey({ type: "project", projectId: id }));
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

/** Assign, replace or clear (null) the project's manager agent. Awaits the server. */
export function useSetProjectManager() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ projectId, managerAgentId }: { projectId: string; managerAgentId: string | null }) =>
      api.setProjectManager(projectId, managerAgentId),
    onSuccess: (project) => {
      qc.setQueryData<Project>(projectKeys.detail(wsId, project.id), (old) => (old ? { ...old, ...project } : project));
    },
    onSettled: (_data, _err, vars) => {
      qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, vars.projectId) });
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

/** Append a memory revision. A stale expectedRevision rejects with ApiError 409. */
export function useSaveProjectManagerMemory() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ projectId, ...data }: { projectId: string; expected_revision: number; body: string; note?: string }) =>
      api.putProjectManagerMemory(projectId, data),
    onSuccess: (memory, vars) => {
      qc.setQueryData(projectKeys.managerMemory(wsId, vars.projectId), memory);
    },
    onSettled: (_data, _err, vars) => {
      qc.invalidateQueries({ queryKey: projectKeys.managerMemory(wsId, vars.projectId) });
      qc.invalidateQueries({ queryKey: projectKeys.managerRevisions(wsId, vars.projectId) });
    },
  });
}
