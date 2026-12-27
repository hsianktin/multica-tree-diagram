"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import { agentQuotaOptions } from "@multica/core/agents";
import { projectListOptions } from "@multica/core/projects/queries";
import { memberListOptions, workspaceKeys } from "@multica/core/workspace/queries";
import {
  ANTIGRAVITY_QUOTA_KEY,
  MAX_RESEARCH_FRONT_WINDOW_MINUTES,
  STEPFUN_QUOTA_KEY,
  isValidProjectFilesFolder,
  quotaAccountKey,
  readWorkspaceFeatures,
  updateWorkspaceFeatures,
  type WorkspaceFeatures,
} from "@multica/core/workspace/features";
import type { Workspace } from "@multica/core/types";
import { quotaProviderLabel } from "../../layout/agent-status-bar-model";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";

type ProjectMode = WorkspaceFeatures["research"]["defaultProjectMode"];

export function FeaturesTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const user = useAuthStore((s) => s.user);
  const qc = useQueryClient();

  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });
  const currentMember = members.find((m) => m.user_id === user?.id) ?? null;
  const canManage =
    currentMember?.role === "owner" || currentMember?.role === "admin";

  const { data: quota } = useQuery({
    ...agentQuotaOptions(wsId),
    enabled: !!wsId,
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId,
  });

  const features = useMemo(
    () => readWorkspaceFeatures(workspace?.settings),
    [workspace?.settings],
  );

  const [savingKey, setSavingKey] = useState<string | null>(null);
  const [folderDrafts, setFolderDrafts] = useState<Record<string, string>>({});
  const [windowDraft, setWindowDraft] = useState<string | null>(null);
  const [daemonDraft, setDaemonDraft] = useState<string | null>(null);

  useEffect(() => {
    setFolderDrafts({});
    setWindowDraft(null);
    setDaemonDraft(null);
  }, [workspace?.id]);

  async function saveFeatures(
    key: string,
    patch: Partial<WorkspaceFeatures>,
  ): Promise<boolean> {
    if (!workspace || !canManage || savingKey) return false;
    setSavingKey(key);
    try {
      const cached = qc
        .getQueryData<Workspace[]>(workspaceKeys.list())
        ?.find((w) => w.id === workspace.id);
      const baseSettings = cached?.settings ?? workspace.settings;
      const updated = await api.updateWorkspace(workspace.id, {
        settings: updateWorkspaceFeatures(baseSettings, patch),
      });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      toast.success(t(($) => $.auto_save.toast_saved), {
        id: "settings-auto-save",
      });
      return true;
    } catch (e) {
      toast.error(
        e instanceof Error ? e.message : t(($) => $.features.toast_save_failed),
      );
      return false;
    } finally {
      setSavingKey(null);
    }
  }

  if (!workspace) return null;

  const disabled = !canManage || savingKey !== null;

  const quotaOptions: { key: string; label: string; detail?: string }[] = [];
  const seenQuotaKeys = new Set<string>();
  if (quota?.configured) {
    for (const account of quota.accounts ?? []) {
      const key = quotaAccountKey(account.provider, account.name);
      if (seenQuotaKeys.has(key)) continue;
      seenQuotaKeys.add(key);
      const label = quotaProviderLabel(account.provider, account.name);
      quotaOptions.push({
        key,
        label,
        detail:
          account.plan && account.plan !== label
            ? account.plan
            : account.name !== label
              ? account.name
              : undefined,
      });
    }
  }
  for (const [key, provider] of [
    [STEPFUN_QUOTA_KEY, "stepfun"],
    [ANTIGRAVITY_QUOTA_KEY, "antigravity"],
  ] as const) {
    if (seenQuotaKeys.has(key)) continue;
    seenQuotaKeys.add(key);
    quotaOptions.push({ key, label: quotaProviderLabel(provider) });
  }

  const toggleQuota = (key: string, checked: boolean) => {
    const hidden = features.statusBar.hiddenQuota.filter((item) => item !== key);
    if (!checked) hidden.push(key);
    void saveFeatures(key, { statusBar: { hiddenQuota: hidden } });
  };

  const saveResearch = (
    key: string,
    overrides: Partial<WorkspaceFeatures["research"]>,
  ) => saveFeatures(key, {
    research: { ...features.research, ...overrides },
  });

  const windowValue =
    windowDraft ?? String(features.research.frontWindowMinutes);
  const parsedWindow = Number(windowValue.trim());
  const windowInvalid =
    windowValue.trim() === "" ||
    !Number.isInteger(parsedWindow) ||
    parsedWindow < 1 ||
    parsedWindow > MAX_RESEARCH_FRONT_WINDOW_MINUTES;

  const daemonValue = daemonDraft ?? features.research.personalDaemonId;

  const commitFolder = async (projectId: string) => {
    const draft = folderDrafts[projectId];
    if (draft === undefined) return;
    const saved = features.projectFiles.folders[projectId] ?? "";
    const trimmed = draft.trim();
    if (trimmed === saved) {
      setFolderDrafts((prev) => {
        const next = { ...prev };
        delete next[projectId];
        return next;
      });
      return;
    }
    if (trimmed !== "" && !isValidProjectFilesFolder(trimmed)) return;
    const folders = { ...features.projectFiles.folders };
    if (trimmed === "") delete folders[projectId];
    else folders[projectId] = trimmed;
    const ok = await saveFeatures(`folder:${projectId}`, {
      projectFiles: { folders },
    });
    if (ok) {
      setFolderDrafts((prev) => {
        const next = { ...prev };
        delete next[projectId];
        return next;
      });
    }
  };

  const commitWindow = async () => {
    if (windowDraft === null) return;
    if (windowInvalid) return;
    if (parsedWindow === features.research.frontWindowMinutes) {
      setWindowDraft(null);
      return;
    }
    const ok = await saveResearch("research:front_window", {
      frontWindowMinutes: parsedWindow,
    });
    if (ok) setWindowDraft(null);
  };

  const commitDaemon = async () => {
    if (daemonDraft === null) return;
    const trimmed = daemonDraft.trim();
    if (trimmed === features.research.personalDaemonId) {
      setDaemonDraft(null);
      return;
    }
    const ok = await saveResearch("research:personal_daemon", {
      personalDaemonId: trimmed,
    });
    if (ok) setDaemonDraft(null);
  };

  const modeOptions: { value: ProjectMode; label: string }[] = [
    {
      value: "development",
      label: t(($) => $.features.research.mode_development),
    },
    {
      value: "research",
      label: t(($) => $.features.research.mode_research),
    },
  ];

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.features)}
      description={t(($) => $.features.description)}
    >
      {!canManage && (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.features.read_only)}
        </p>
      )}

      <SettingsSection
        title={t(($) => $.features.status_bar.title)}
        description={t(($) => $.features.status_bar.description)}
      >
        <SettingsCard>
          {quotaOptions.map((option) => {
            const visible = !features.statusBar.hiddenQuota.includes(option.key);
            return (
              <SettingsRow
                key={option.key}
                label={option.label}
                description={option.detail}
              >
                <Switch
                  checked={visible}
                  disabled={disabled}
                  aria-label={t(($) => $.features.status_bar.show_quota, {
                    name: option.label,
                  })}
                  onCheckedChange={(checked) => toggleQuota(option.key, checked)}
                />
              </SettingsRow>
            );
          })}
        </SettingsCard>
      </SettingsSection>

      <SettingsSection
        title={t(($) => $.features.project_files.title)}
        description={t(($) => $.features.project_files.description)}
      >
        <SettingsCard>
          {projects.length === 0 ? (
            <SettingsRow
              label={t(($) => $.features.project_files.empty)}
            >
              <span />
            </SettingsRow>
          ) : (
            projects.map((project) => {
              const saved = features.projectFiles.folders[project.id] ?? "";
              const draft = folderDrafts[project.id];
              const value = draft ?? saved;
              const trimmed = value.trim();
              const invalid =
                trimmed !== "" && !isValidProjectFilesFolder(trimmed);
              return (
                <SettingsRow
                  key={project.id}
                  label={project.title}
                  description={
                    invalid
                      ? t(($) => $.features.project_files.folder_invalid)
                      : t(($) => $.features.project_files.folder_label)
                  }
                  size="text"
                  align="start"
                >
                  <Input
                    value={value}
                    disabled={disabled}
                    aria-invalid={invalid || undefined}
                    aria-label={`${t(($) => $.features.project_files.folder_label)} — ${project.title}`}
                    placeholder={t(
                      ($) => $.features.project_files.folder_placeholder,
                    )}
                    onChange={(e) => {
                      const next = e.target.value;
                      setFolderDrafts((prev) => ({
                        ...prev,
                        [project.id]: next,
                      }));
                    }}
                    onBlur={() => void commitFolder(project.id)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") e.currentTarget.blur();
                      if (e.key === "Escape") {
                        setFolderDrafts((prev) => {
                          const next = { ...prev };
                          delete next[project.id];
                          return next;
                        });
                      }
                    }}
                  />
                </SettingsRow>
              );
            })
          )}
        </SettingsCard>
      </SettingsSection>

      <SettingsSection
        title={t(($) => $.features.research.title)}
        description={t(($) => $.features.research.description)}
      >
        <SettingsCard>
          <SettingsRow
            label={t(($) => $.features.research.default_mode)}
            description={t(
              ($) => $.features.research.default_mode_description,
            )}
            size="select"
          >
            <Select
              items={modeOptions}
              value={features.research.defaultProjectMode}
              disabled={disabled}
              onValueChange={(next) => {
                if (
                  !next ||
                  next === features.research.defaultProjectMode
                ) {
                  return;
                }
                void saveResearch("research:default_mode", {
                  defaultProjectMode: next as ProjectMode,
                });
              }}
            >
              <SelectTrigger
                size="sm"
                className="w-full"
                aria-label={t(($) => $.features.research.default_mode)}
              >
                <SelectValue>
                  {
                    modeOptions.find(
                      (option) =>
                        option.value === features.research.defaultProjectMode,
                    )?.label
                  }
                </SelectValue>
              </SelectTrigger>
              <SelectContent align="end">
                {modeOptions.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {option.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </SettingsRow>

          <SettingsRow
            label={t(($) => $.features.research.front_window)}
            description={
              windowInvalid
                ? t(($) => $.features.research.front_window_invalid)
                : t(($) => $.features.research.front_window_description)
            }
            size="code"
          >
            <Input
              type="number"
              min={1}
              max={MAX_RESEARCH_FRONT_WINDOW_MINUTES}
              step={1}
              value={windowValue}
              disabled={disabled}
              aria-invalid={windowInvalid || undefined}
              aria-label={t(($) => $.features.research.front_window)}
              onChange={(e) => setWindowDraft(e.target.value)}
              onBlur={() => void commitWindow()}
              onKeyDown={(e) => {
                if (e.key === "Enter") e.currentTarget.blur();
                if (e.key === "Escape") setWindowDraft(null);
              }}
            />
          </SettingsRow>

          <SettingsRow
            label={t(($) => $.features.research.personal_daemon)}
            description={t(
              ($) => $.features.research.personal_daemon_description,
            )}
            size="text"
            align="start"
          >
            <Input
              value={daemonValue}
              disabled={disabled}
              placeholder={t(
                ($) => $.features.research.personal_daemon_placeholder,
              )}
              aria-label={t(($) => $.features.research.personal_daemon)}
              onChange={(e) => setDaemonDraft(e.target.value)}
              onBlur={() => void commitDaemon()}
              onKeyDown={(e) => {
                if (e.key === "Enter") e.currentTarget.blur();
                if (e.key === "Escape") setDaemonDraft(null);
              }}
            />
          </SettingsRow>
        </SettingsCard>
      </SettingsSection>
    </SettingsTab>
  );
}

