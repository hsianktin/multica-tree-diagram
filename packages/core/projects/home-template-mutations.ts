import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { writeProjectHomeSettings, type ProjectHomeSettings } from "./home-template";

/**
 * Save the workspace's Home templates. The server replaces `settings` whole,
 * so the write starts from the workspace's current settings and only swaps
 * the `project_home` key. Awaits the server; the dialog closes on success.
 */
export function useSaveProjectHomeSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ workspace, next }: { workspace: Workspace; next: ProjectHomeSettings }) =>
      api.updateWorkspace(workspace.id, { settings: writeProjectHomeSettings(workspace.settings, next) }),
    onSuccess: (updated) => {
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
    },
  });
}

/**
 * Upload an image as a project's cover and point its override at it. The
 * file lands in workspace attachment storage, which the app serves from its
 * own origin, so the cover loads wherever Multica is opened.
 */
export function useSetProjectCover() {
  const save = useSaveProjectHomeSettings();
  return useMutation({
    mutationFn: async ({
      workspace,
      settings,
      projectId,
      file,
    }: {
      workspace: Workspace;
      settings: ProjectHomeSettings;
      projectId: string;
      /** null removes the cover. */
      file: File | null;
    }) => {
      const current = settings.projects[projectId] ?? {};
      const { cover: _c, cover_credit: _cc, cover_source: _cs, ...rest } = current;
      const override = file ? { ...rest, cover: (await api.uploadFile(file)).url } : rest;
      const projects = { ...settings.projects };
      if (Object.keys(override).length > 0) projects[projectId] = override;
      else delete projects[projectId];
      return save.mutateAsync({ workspace, next: { ...settings, projects } });
    },
  });
}
