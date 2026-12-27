"use client";

import { useState } from "react";
import { skipToken, useQuery, type QueryKey } from "@tanstack/react-query";
import { ArrowUp, Download, FileText, Folder, Paperclip, RefreshCw } from "lucide-react";
import { projectFilesOptions } from "@multica/core/projects/queries";
import { useSaveProjectFile, useAttachProjectFile, useDownloadProjectFile } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { ApiError } from "@multica/core/api";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Input } from "@multica/ui/components/ui/input";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useT } from "../../i18n";
import { useProjectFilePreview } from "./project-file-preview";
import { AttachmentList } from "../../issues/components/comment-card";
import { downloadBlob } from "../../editor/utils/mermaid-export";
import { ProjectResourcesSection } from "./project-resources-section";

type ProjectFilesProps = { wsId: string; projectId: string };

export function ProjectFiles(props: ProjectFilesProps) {
  return <FilesPane key={JSON.stringify([props.wsId, props.projectId])} {...props} />;
}

// Keep one completed query observed without refetching it. Preview queries have
// gcTime 0, so leaving this folder or replacing this key releases the bytes.
function PreviousPreview({ queryKey }: { queryKey: QueryKey }) {
  useQuery({ queryKey, queryFn: skipToken, gcTime: 0 });
  return null;
}

function FilesPane({ wsId, projectId }: ProjectFilesProps) {
  const { t, i18n } = useT("projects");
  const { t: common } = useT("common");
  const [draft, setDraft] = useState<{ base: string; text: string }>();
  const [renderDraft, setRenderDraft] = useState(false);
  const [issue, setIssue] = useState<string>();
  const save = useSaveProjectFile(wsId, projectId);
  const link = useAttachProjectFile(wsId, projectId);
  const [path, setPath] = useState("");
  const [selected, setSelected] = useState("");
  const [search, setSearch] = useState("");
  const files = useQuery(projectFilesOptions(wsId, projectId, path));
  const download = useDownloadProjectFile(projectId);
  const matches = (name: string) => name.toLowerCase().includes(search.trim().toLowerCase());
  const join = (name: string) => (path ? path + "/" + name : name);
  const [previous, setPrevious] = useState<{ key: QueryKey; listing: number }>();
  const listing = files.isError || files.failureReason ? undefined : files.data;
  const entries = listing?.entries.filter((entry) => matches(entry.name)) ?? [];
  const attachments = listing?.attachments.filter((a) => matches(a.filename + " " + a.issue_title)) ?? [];
  const attachment = attachments.find((a) => "attachment/" + a.id === selected);
  const entry = listing?.mounted ? entries.find((row) => !row.directory && "file/" + row.name === selected) : undefined;
  const preview = useProjectFilePreview(wsId, projectId, path, entry, files.refetch, "browser");
  const refresh = () => {
    setPrevious(undefined);
    return preview.refresh();
  };
  const { active, ready, text } = preview;
  const choose = (selection: string) => {
    if (selection !== selected) {
      const key = preview.key;
      setPrevious(selection.startsWith("file/") && ready && !active.isFetching
        ? { key, listing: files.dataUpdatedAt }
        : undefined);
    }
    setSelected(selection);
    setIssue(undefined);
    link.reset();
    save.reset();
    download.reset();
  };
  const open = (folder: string) => {
    setSearch("");
    choose("");
    setPath(folder);
  };
  const rowClass =
    "flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-2 text-left text-body hover:bg-muted aria-pressed:bg-accent aria-pressed:font-medium";
  return (
    <section
      aria-label={t(($) => $.files.title)}
      className="flex min-h-0 flex-1 flex-col overflow-y-auto border-t md:flex-row"
    >
      {previous && previous.listing === files.dataUpdatedAt && listing?.mounted && !active.isError && !active.failureReason && (
        <PreviousPreview queryKey={previous.key} />
      )}
      <aside inert={Boolean(draft) || link.isPending} className="w-full shrink-0 space-y-3 border-b p-3 md:w-[36%] md:overflow-y-auto md:border-r md:border-b-0">
        <div className="flex items-center gap-1">
          <h2 className="mr-auto font-medium">{t(($) => $.files.title)}</h2>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.files.refresh)}
            disabled={files.isFetching}
            onClick={() => void refresh()}
          >
            <RefreshCw />
          </Button>
        </div>
        {listing?.mounted && (
          <nav className="flex flex-wrap items-center gap-1 text-label" aria-label={t(($) => $.files.folder)}>
            <button className="font-medium hover:underline" onClick={() => open("")}>{t(($) => $.files.folder)}</button>
            {path && path.split("/").map((part, i, parts) => (
              <span key={i} className="max-w-full truncate">/ <button className="hover:underline" onClick={() => open(parts.slice(0, i + 1).join("/"))}>{part}</button></span>
            ))}
          </nav>
        )}
        <Input
          type="search"
          value={search}
          placeholder={t(($) => $.files.search)}
          aria-label={t(($) => $.files.search)}
          onChange={(e) => setSearch(e.target.value)}
        />
        {path && (
          <Button
            size="sm"
            className="max-w-full"
            variant="outline"
            aria-label={t(($) => $.files.back)}
            onClick={() => open(path.split("/").slice(0, -1).join("/"))}
          >
            <ArrowUp />
            <span className="truncate">{path}</span>
          </Button>
        )}
        {files.isPending && <Skeleton className="h-24" />}
        {files.isError && <p role="alert">{t(($) => $.files.failed)}</p>}
        {listing && (
          <>
            {!listing.mounted && (
              <p className="text-label text-muted-foreground">{t(($) => $.files.unmounted)}</p>
            )}
            {entries.length > 0 && (
              <div>
                {entries.map((row) => (
                  <button
                    key={row.name}
                    className={rowClass}
                    aria-pressed={entry === row}
                    onClick={() => (row.directory ? open(join(row.name)) : choose("file/" + row.name))}
                  >
                    {row.directory ? (
                      <Folder className="size-4 shrink-0 text-info" />
                    ) : (
                      <FileText className="size-4 shrink-0" />
                    )}
                    <span className="truncate" title={row.name}>
                      {row.name}
                    </span>
                  </button>
                ))}
              </div>
            )}
            {attachments.length > 0 && (
              <div>
                <h3 className="mb-1 text-label text-muted-foreground">{t(($) => $.files.attachments)}</h3>
                {attachments.map((row) => (
                  <button
                    key={row.id}
                    className={rowClass}
                    aria-pressed={attachment === row}
                    onClick={() => choose("attachment/" + row.id)}
                  >
                    <Paperclip className="size-4 shrink-0" />
                    <span className="min-w-0">
                      <span className="block truncate">{row.filename}</span>
                      <span className="block truncate text-caption font-normal text-muted-foreground">
                        {row.issue_title} · {new Date(row.created_at).toLocaleDateString(i18n.language)}
                      </span>
                    </span>
                  </button>
                ))}
              </div>
            )}
            {!entries.length && !attachments.length && (
              <p className="text-label text-muted-foreground">{t(($) => $.files.empty)}</p>
            )}
          </>
        )}
        {!path && <ProjectResourcesSection projectId={projectId} />}
      </aside>
      <div className="min-w-0 flex-1 p-5 [overflow-wrap:anywhere] md:overflow-auto">
        {attachment ? (
          <>
            <AttachmentList key={attachment.id} attachments={[attachment]} />
          </>
        ) : entry ? (
          <>
            <div className="mb-4 flex flex-wrap items-center gap-2 border-b pb-3">
              <div className="mr-auto min-w-0">
                <h2 className="font-semibold">{entry.name}</h2>
                <span className="text-label text-muted-foreground">
                  {entry.size.toLocaleString(i18n.language, { style: "unit", unit: "byte" })} ·{" "}
                  {new Date(entry.modified).toLocaleString(i18n.language)}
                </span>
              </div>
              {draft ? (
                <>
                  <Button size="sm" variant="outline" onClick={() => setRenderDraft(!renderDraft)}>
                    {renderDraft ? t(($) => $.home.edit) : t(($) => $.tree.inspector.preview)}
                  </Button>
                  <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => { setDraft(undefined); save.reset(); }}>
                    {common(($) => $.cancel)}
                  </Button>
                  <Button size="sm" disabled={save.isPending || draft.base === draft.text}
                    onClick={() => save.mutate({ path: join(entry.name), ...draft }, { onSuccess: () => setDraft(undefined) })}>
                    {common(($) => $.save)}
                  </Button>
                </>
              ) : (
                <>
                  {entry.editable && ready && text.data !== undefined && (
                    <Button size="sm" variant="outline" disabled={link.isPending} onClick={() => {
                      if (text.data === undefined) return;
                      setRenderDraft(false);
                      setIssue(undefined);
                      save.reset();
                      setDraft({ base: text.data, text: text.data });
                    }}>{t(($) => $.home.edit)}</Button>
                  )}
                  <Button size="sm" variant="outline" disabled={link.isPending} onClick={() => { link.reset(); setIssue(""); }}>
                    <Paperclip />{t(($) => $.files.attach)}
                  </Button>
                </>
              )}
              <Button
                variant="outline"
                size="sm"
                disabled={download.isPending}
                onClick={() => {
                  const name = entry.name;
                  download.mutate(join(name), { onSuccess: (blob) => downloadBlob(blob, name) });
                }}
              >
                <Download />
                {t(($) => $.files.download)}
              </Button>
            </div>
            {issue !== undefined && (
              <form className="mb-3 flex gap-2" onSubmit={(event) => {
                event.preventDefault();
                if (issue.trim() && !link.isPending) link.mutate({ path: join(entry.name), issue: issue.trim() }, { onSuccess: () => setIssue(undefined) });
              }}>
                <Input className="max-w-64" aria-label={t(($) => $.files.issue)} placeholder={t(($) => $.files.issue)}
                  value={issue} disabled={link.isPending} onChange={(e) => setIssue(e.target.value)} />
                <Button type="submit" size="sm" disabled={!issue.trim() || link.isPending}>{t(($) => $.files.link)}</Button>
                <Button type="button" size="sm" variant="ghost" disabled={link.isPending} onClick={() => { setIssue(undefined); link.reset(); }}>{common(($) => $.cancel)}</Button>
              </form>
            )}
            {link.isSuccess && <p role="status" className="mb-3 text-label">{t(($) => $.files.linked)}</p>}
            {link.isError && <p role="alert">{t(($) => $.files.linkFailed)}</p>}
            {save.isSuccess && <p role="status" className="mb-3 text-label">{t(($) => $.files.saved)}</p>}
            {save.isError && <p role="alert">{save.error instanceof ApiError && save.error.status === 409
              ? t(($) => $.files.conflict) : t(($) => $.files.saveFailed)}</p>}
            {(preview.failed || download.isError) && <p role="alert">{t(($) => $.files.failed)}</p>}
            {draft && !renderDraft ? (
              <Textarea className="min-h-[45vh] font-mono text-body" aria-label={t(($) => $.files.content)}
                disabled={save.isPending} value={draft.text} onChange={(e) => setDraft({ ...draft, text: e.target.value })} />
            ) : preview.render(draft?.text)}
          </>
        ) : draft ? (
          <div className="flex gap-2">
            <Button variant="outline" disabled={files.isFetching} onClick={() => void refresh()}>
              {t(($) => $.files.refresh)}
            </Button>
            <Button variant="ghost" disabled={save.isPending} onClick={() => { setDraft(undefined); save.reset(); }}>
              {common(($) => $.cancel)}
            </Button>
          </div>
        ) : (
          <p className="py-10 text-center text-body text-muted-foreground">{t(($) => $.files.choose)}</p>
        )}
      </div>
    </section>
  );
}
