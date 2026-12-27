"use client";

import { useEffect, useRef, useState } from "react";
import { ImagePlus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DEFAULT_PROJECT_HOME_TEMPLATE,
  PROJECT_HOME_SETTINGS_KEY,
  readProjectHomeSettings,
} from "@multica/core/projects/home-template";
import { useSaveProjectHomeSettings, useSetProjectCover } from "@multica/core/projects/home-template-mutations";
import { useT } from "../../i18n";
import { useProjectHomeTemplate } from "./project-home-data";

type Scope = "project" | "shared";

const pretty = (value: unknown) => JSON.stringify(value, null, 2);

/**
 * Edit the Home layout as JSON: the workspace-wide shared template, or this
 * project's override on top of it. Validation runs through the same reader
 * the renderer uses, so what saves is what renders.
 */
export function ProjectHomeCustomize({
  projectId,
  open,
  onOpenChange,
}: {
  projectId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("projects");
  const { workspace, settings } = useProjectHomeTemplate(projectId);
  const save = useSaveProjectHomeSettings();
  const setCover = useSetProjectCover();
  const fileRef = useRef<HTMLInputElement | null>(null);
  const override = settings.projects[projectId];

  const changeCover = (file: File | null) => {
    if (!workspace) return;
    setError(null);
    setCover.mutate(
      { workspace, settings, projectId, file },
      {
        onSuccess: () => toast.success(t(($) => $.home.saved)),
        onError: (e) => setError((e as Error).message),
      },
    );
  };
  const [scope, setScope] = useState<Scope>("project");
  const [drafts, setDrafts] = useState<Record<Scope, string>>({ project: "", shared: "" });
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setDrafts({
      project: pretty(settings.projects[projectId] ?? {}),
      shared: pretty(settings.root),
    });
    setError(null);
  }, [open, settings, projectId]);

  const handleSave = () => {
    if (!workspace) return;
    let parsed: unknown;
    try {
      parsed = JSON.parse(drafts[scope] || "{}");
    } catch (e) {
      setError(`${t(($) => $.home.invalid_json)}: ${(e as Error).message}`);
      return;
    }
    const candidate =
      scope === "shared"
        ? { root: parsed, projects: settings.projects }
        : { root: settings.root, projects: { ...settings.projects, [projectId]: parsed } };
    const next = readProjectHomeSettings({ [PROJECT_HOME_SETTINGS_KEY]: candidate });
    // Editing one project must not freeze the shared default into storage.
    if (scope === "project") next.root = settings.root;
    if (scope === "project" && Object.keys(next.projects[projectId] ?? {}).length === 0) {
      delete next.projects[projectId];
    }
    setError(null);
    save.mutate(
      { workspace, next },
      {
        onSuccess: () => {
          toast.success(t(($) => $.home.saved));
          onOpenChange(false);
        },
        onError: (e) => setError((e as Error).message),
      },
    );
  };

  const handleReset = () => {
    setDrafts((d) => ({ ...d, [scope]: scope === "shared" ? pretty(DEFAULT_PROJECT_HOME_TEMPLATE) : "{}" }));
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.home.customize)}</DialogTitle>
          <DialogDescription>{t(($) => $.home.customize_hint)}</DialogDescription>
        </DialogHeader>
        <div className="flex items-center gap-4">
          <div className="relative aspect-[16/9] w-36 shrink-0 overflow-hidden rounded-lg bg-muted">
            {override?.cover && <img src={override.cover} alt="" className="size-full object-cover" />}
          </div>
          <div className="min-w-0 flex-1">
            <div className="text-label font-medium">{t(($) => $.home.cover)}</div>
            <div className="mt-0.5 truncate text-caption text-muted-foreground">
              {override?.cover_credit ?? t(($) => $.home.cover_hint)}
            </div>
            <div className="mt-2 flex gap-1.5">
              <Button size="sm" variant="outline" disabled={setCover.isPending || !workspace} onClick={() => fileRef.current?.click()}>
                <ImagePlus />
                {override?.cover ? t(($) => $.home.replace_cover) : t(($) => $.home.upload_cover)}
              </Button>
              {override?.cover && (
                <Button size="sm" variant="ghost" disabled={setCover.isPending} onClick={() => changeCover(null)}>
                  <Trash2 />
                  {t(($) => $.home.remove_cover)}
                </Button>
              )}
            </div>
            <input
              ref={fileRef}
              type="file"
              accept="image/*"
              className="hidden"
              onChange={(e) => {
                const file = e.target.files?.[0];
                e.target.value = "";
                if (file) changeCover(file);
              }}
            />
          </div>
        </div>
        <Tabs value={scope} onValueChange={(v) => setScope(v as Scope)}>
          <TabsList>
            <TabsTrigger value="project">{t(($) => $.home.scope_project)}</TabsTrigger>
            <TabsTrigger value="shared">{t(($) => $.home.scope_shared)}</TabsTrigger>
          </TabsList>
        </Tabs>
        <Textarea
          aria-label={scope === "shared" ? t(($) => $.home.scope_shared) : t(($) => $.home.scope_project)}
          value={drafts[scope]}
          onChange={(e) => setDrafts((d) => ({ ...d, [scope]: e.target.value }))}
          spellCheck={false}
          className="h-80 resize-none font-mono text-caption"
        />
        {error && <p className="text-caption text-destructive">{error}</p>}
        <DialogFooter>
          <Button variant="ghost" onClick={handleReset}>
            {t(($) => $.home.reset)}
          </Button>
          <Button onClick={handleSave} disabled={save.isPending || !workspace}>
            {t(($) => $.home.save)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
