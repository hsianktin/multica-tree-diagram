import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { api, PreviewTooLargeError } from "../api";
import type { IssueProgressTarget, PinConversation } from "../api/schemas";
import type { CoordinationWindow } from "./coordination";

export const projectKeys = {
  all: (wsId: string) => ["projects", wsId] as const,
  list: (wsId: string) => [...projectKeys.all(wsId), "list"] as const,
  detail: (wsId: string, id: string) =>
    [...projectKeys.all(wsId), "detail", id] as const,
  files: (wsId: string, id: string, path: string) => [...projectKeys.all(wsId), "files", id, path] as const,
  // Outside `all` on purpose: every project event invalidates `all`, and
  // reading unchanged bytes again reloads the reader's open PDF. The preview
  // key carries the file's revision, so a changed file is read under a new key.
  fileContent: (wsId: string, id: string, path: string) => ["project-file-content", wsId, id, path] as const,
  reports: (wsId: string, id: string) => [...projectKeys.all(wsId), "reports", id] as const,
  issueProgress: (wsId: string, projectId: string) =>
    [...projectKeys.all(wsId), "issue-progress", projectId] as const,
  tree: (wsId: string, id: string) => [...projectKeys.all(wsId), "tree", id] as const,
  swimlanes: (wsId: string, id: string) => [...projectKeys.all(wsId), "swimlanes", id] as const,
  messages: (wsId: string, id: string, nodeId: string | null) =>
    [...projectKeys.all(wsId), "messages", id, nodeId] as const,
  coordination: (wsId: string, id: string) => [...projectKeys.all(wsId), "coordination", id] as const,
  consensus: (wsId: string, id: string) => [...projectKeys.all(wsId), "consensus", id] as const,
  // Under `all` so any project:* realtime event (including
  // project:manager_memory_updated) refreshes the memory views.
  managerMemory: (wsId: string, id: string, revision?: number) =>
    [...projectKeys.all(wsId), "manager-memory", id, revision ?? "latest"] as const,
  managerRevisions: (wsId: string, id: string) =>
    [...projectKeys.all(wsId), "manager-revisions", id] as const,
};

/**
 * Make the cached proposition tree end on a read that starts now. A read
 * already in flight may predate a Front change this client only learns of
 * now (an event, or the scope being confirmed after Front changes it was not
 * subscribed to), so it must not settle as the authoritative snapshot.
 * Invalidation cancels and restarts a refetch of cached data, but joins a
 * first load with nothing cached; that one is cancelled and fetched again.
 */
export function restartProjectTreeRead(qc: QueryClient, wsId: string, projectId: string): Promise<void> {
  const queryKey = projectKeys.tree(wsId, projectId);
  const cached = qc.getQueryData(queryKey) !== undefined;
  if (cached || qc.isFetching({ queryKey, exact: true }) === 0) {
    return qc.invalidateQueries({ queryKey, exact: true, refetchType: "all" });
  }
  return qc
    .cancelQueries({ queryKey, exact: true })
    .then(() => qc.refetchQueries({ queryKey, exact: true }));
}

export function projectListOptions(wsId: string) {
  return queryOptions({
    queryKey: projectKeys.list(wsId),
    queryFn: () => api.listProjects(),
    select: (data) => data.projects,
  });
}

export function projectDetailOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.detail(wsId, id),
    queryFn: () => api.getProject(id),
  });
}

/**
 * Visibility depends on the viewer, so the key carries the member. States age
 * without any event (a quiet hand-off becomes a stopped one), hence the timer.
 */
export function projectCoordinationOptions(wsId: string, id: string, memberId: string, window: CoordinationWindow) {
  return queryOptions({
    queryKey: [...projectKeys.coordination(wsId, id), memberId, window] as const,
    queryFn: ({ signal }) => api.getProjectCoordination(wsId, id, window, signal),
    enabled: !!wsId && !!id && !!memberId,
    staleTime: 15_000,
    refetchInterval: 60_000,
    retry: 1,
  });
}

export function projectManagerMemoryOptions(wsId: string, id: string, revision?: number) {
  return queryOptions({
    queryKey: projectKeys.managerMemory(wsId, id, revision),
    queryFn: () => api.getProjectManagerMemory(id, revision),
  });
}

export function projectManagerRevisionsOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.managerRevisions(wsId, id),
    queryFn: () => api.listProjectManagerMemoryRevisions(id, { limit: 100 }),
  });
}

export function conversationFilePinsKey(wsId: string, conversation: PinConversation) {
  return ["conversation-file-pins", wsId, conversation.kind, conversation.id] as const;
}

export function conversationFilePinsOptions(wsId: string, conversation: PinConversation, projectId?: string | null) {
  return queryOptions({
    // A conversation can move projects. Its attachment pins survive, but the
    // server filters out paths from the previous project on the next read.
    queryKey: [...conversationFilePinsKey(wsId, conversation), projectId || null] as const,
    queryFn: () => api.listConversationFilePins(conversation),
    enabled: !!wsId && !!conversation.id,
    staleTime: 0,
    retry: false,
  });
}

export function projectFilesOptions(wsId: string, id: string, path: string) {
  return queryOptions({
    queryKey: projectKeys.files(wsId, id, path),
    queryFn: () => api.listProjectFiles(id, path),
  });
}

// The file can grow between listing and download. Bound retained data by
// checking the actual response before caching a blob or decoding its text.
async function readPreview(id: string, path: string, signal: AbortSignal, maxBytes: number, attachment?: { conversation: PinConversation; id: string }) {
  const blob = attachment
    ? await api.getConversationPinAttachment(attachment.conversation, attachment.id, signal)
    : await api.getProjectFile(id, path, signal);
  signal.throwIfAborted();
  if (blob.size > maxBytes) throw new PreviewTooLargeError();
  return blob;
}

// A project path can change or unmount, so its bytes leave with the reader. An
// attachment is immutable and stays briefly for the next open or file switch.
function previewRetention(attachment: { id: string } | undefined) {
  return attachment ? { staleTime: Infinity, gcTime: 60_000 } : { staleTime: 30_000, gcTime: 0 };
}

export function projectFileMediaOptions(wsId: string, id: string, path: string, modified: string, attachment?: { conversation: PinConversation; id: string }) {
  return queryOptions({
    queryKey: [...projectKeys.fileContent(wsId, id, path), "media", modified, attachment] as const,
    queryFn: ({ signal }) => readPreview(id, path, signal, 25 * 1024 * 1024, attachment),
    enabled: Boolean(path),
    ...previewRetention(attachment),
    refetchOnReconnect: (query) => query.state.data === undefined,
  });
}

export function projectFileTextOptions(wsId: string, id: string, path: string, modified: string, attachment?: { conversation: PinConversation; id: string }) {
  return queryOptions({
    queryKey: [...projectKeys.fileContent(wsId, id, path), "text", modified, attachment] as const,
    queryFn: async ({ signal }) => {
      const blob = await readPreview(id, path, signal, 1024 * 1024, attachment);
      const bytes = await blob.arrayBuffer();
      signal.throwIfAborted();
      return new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    },
    enabled: Boolean(path),
    ...previewRetention(attachment),
    refetchOnReconnect: (query) => query.state.data === undefined,
  });
}

export function projectReportsOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.reports(wsId, id),
    queryFn: () => api.projectReports(id),
    refetchInterval: 30_000,
  });
}

export function projectReportOptions(wsId: string, id: string, kind: "status" | "final", version: number) {
  return queryOptions({
    queryKey: [...projectKeys.reports(wsId, id), kind, version] as const,
    queryFn: () => api.getProjectReport(id, kind, version),
    staleTime: Infinity,
    enabled: version > 0,
  });
}

export function projectTreeOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.tree(wsId, id),
    queryFn: () => api.getProjectTree(id),
  });
}

export function projectSwimlanesOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.swimlanes(wsId, id),
    queryFn: ({ signal }) => api.getProjectSwimlanes(id, signal),
    // Settling a task need not append another span. Also advance the 24-hour window.
    refetchInterval: 30_000,
  });
}

export function projectMessagesOptions(wsId: string, id: string, nodeId: string | null) {
  return queryOptions({
    queryKey: projectKeys.messages(wsId, id, nodeId),
    queryFn: ({ signal }) => api.listProjectMessages(wsId, id, nodeId, signal),
  });
}

export function projectConsensusOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: projectKeys.consensus(wsId, id),
    queryFn: ({ signal }) => api.getProjectConsensus(id, signal),
    retry: false,
  });
}

export function issueProgressOptions(wsId: string, target: IssueProgressTarget) {
  return queryOptions({
    queryKey: [...projectKeys.issueProgress(wsId, target.projectId), target.issueId, target.nodeId ?? null] as const,
    queryFn: ({ signal }) => api.getIssueProgress(target, signal),
    refetchInterval: 10_000,
  });
}
