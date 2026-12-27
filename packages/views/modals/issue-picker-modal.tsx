"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useState, useEffect } from "react";
import type { Issue } from "@multica/core/types";
import { api } from "@multica/core/api";
import {
  Command,
  CommandDialog,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
} from "@multica/ui/components/ui/command";
import { StatusIcon } from "../issues/components/status-icon";
import { useT } from "../i18n";

interface IssuePickerModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  excludeIds?: string[];
  onSelect: (issue: Issue) => void;
  /** Scope the results to eligible issues, or to local sibling nodes. */
  scope?: {
    candidates: { id: string; title: string }[];
    localOnly: boolean;
    placeholder: string;
    notice?: string;
    onSelectId: (id: string) => void;
  };
}

export function IssuePickerModal({
  open,
  onOpenChange,
  title,
  description,
  excludeIds,
  onSelect,
  scope,
}: IssuePickerModalProps) {
  const { t } = useT("modals");
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<Issue[]>([]);
  const [isLoading, setIsLoading] = useState(false);
  const localOnly = scope?.localOnly;
  const limit = scope ? 50 : 20;

  useEffect(() => {
    if (!open) {
      setQuery("");
      setResults([]);
      setIsLoading(false);
      return;
    }
    if (!query.trim() || localOnly) return;
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      try {
        const res = await api.searchIssues({
          q: query.trim(),
          limit,
          include_closed: true,
          signal: controller.signal,
        });
        if (!controller.signal.aborted) setResults(res.issues);
      } catch {
        // Local title matches remain available when the search fails.
      } finally {
        if (!controller.signal.aborted) setIsLoading(false);
      }
    }, 300);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [open, query, limit, localOnly]);

  // A workspace search may hit its limit before it reaches this project.
  const allowed = scope && new Set(scope.candidates.map((c) => c.id));
  const issues = results.filter((issue) => !excludeIds?.includes(issue.id) && (!allowed || allowed.has(issue.id)));
  const found = new Set(issues.map((issue) => issue.id));
  const needle = query.trim().toLowerCase();
  const local = needle && scope
    ? scope.candidates.filter((c) => !found.has(c.id) && c.title.toLowerCase().includes(needle)).slice(0, limit)
    : [];

  return (
    <CommandDialog
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      description={description}
      className={scope ? "top-1/2 -translate-y-1/2 grid-cols-1 sm:max-w-lg" : undefined}
    >
      <Command shouldFilter={false}>
        <CommandInput
          placeholder={scope?.placeholder ?? t(($) => $.issue_picker.search_placeholder)}
          value={query}
          onValueChange={(v) => {
            setQuery(v);
            setResults([]);
            setIsLoading(!localOnly && !!v.trim());
          }}
        />
        <CommandList className={scope ? "max-h-[min(45dvh,18rem)]" : undefined}>
          {scope?.notice && (
            <div className="py-6 text-center text-body text-muted-foreground" role="status">{scope.notice}</div>
          )}
          {!scope?.notice && isLoading && !local.length && (
            <div className="py-6 text-center text-body text-muted-foreground">
              {t(($) => $.issue_picker.searching)}
            </div>
          )}
          {!scope?.notice && !isLoading && query.trim() && !issues.length && !local.length && (
            <CommandEmpty>{t(($) => $.issue_picker.no_results)}</CommandEmpty>
          )}
          {!scope?.notice && !isLoading && !query.trim() && (
            <div className="py-6 text-center text-body text-muted-foreground">
              {t(($) => $.issue_picker.prompt_to_search)}
            </div>
          )}
          {!scope?.notice && (issues.length > 0 || local.length > 0) && (
            <CommandGroup>
              {issues.map((issue) => (
                <CommandItem
                  key={issue.id}
                  className={scope ? "min-h-10" : undefined}
                  value={issue.id}
                  onSelect={() => {
                    onSelect(issue);
                    onOpenChange(false);
                  }}
                >
                  <StatusIcon
                    status={issue.status}
                    category={issueStatusCategory(issue) ?? undefined}
                    className="h-3.5 w-3.5 shrink-0"
                  />
                  <span className="text-muted-foreground shrink-0">{issue.identifier}</span>
                  <span className={scope ? "line-clamp-2 [overflow-wrap:anywhere]" : "truncate"}>{issue.title}</span>
                </CommandItem>
              ))}
              {scope && local.map((candidate) => (
                <CommandItem key={candidate.id} value={candidate.id} className="min-h-10"
                  onSelect={() => {
                    scope.onSelectId(candidate.id);
                    onOpenChange(false);
                  }}
                >
                  <span className="line-clamp-2 [overflow-wrap:anywhere]">{candidate.title}</span>
                </CommandItem>
              ))}
            </CommandGroup>
          )}
        </CommandList>
        {scope && <p className="border-t px-3 py-2 text-caption text-muted-foreground">{description}</p>}
      </Command>
    </CommandDialog>
  );
}
