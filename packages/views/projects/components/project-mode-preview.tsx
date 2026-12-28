import type { Project } from "@multica/core/types";
import { useT } from "../../i18n";

type Entry = NonNullable<Project["mode_mapping"]>[number];
const categories = ["create_node", "create_issue", "keep", "inherit", "skip", "dependency", "restore_parent"] as const;
type Category = typeof categories[number];

function category(action: string): Category {
  switch (action) {
    case "create_root":
    case "create_node": return "create_node";
    case "create_issue": return "create_issue";
    case "keep":
    case "keep_parent": return "keep";
    case "inherit": return "inherit";
    case "create_dependency":
    case "keep_dependency": return "dependency";
    case "restore_parent": return "restore_parent";
    default: return "skip";
  }
}

const actions = ["create_root", "create_node", "create_issue", "keep", "keep_parent", "inherit", "skip", "create_dependency", "keep_dependency", "skip_dependency", "restore_parent", "skip_parent"] as const;
const reasons = ["manager issue", "parent outside project", "closed issue", "nearest linked ancestor or root", "target outside mapped nodes", "cycle", "node has no backing issue", "automatic default root", "existing issue parent", "parent chain outside project"] as const;

export function ProjectModePreview({ entries }: { entries: Entry[] }) {
  const { t } = useT("projects");
  const groups = categories.map((key) => ({ key, entries: entries.filter((entry) => category(entry.action) === key) }));
  const actionLabel = (action: string) => {
    const key = actions.find((item) => item === action);
    return key ? t(($) => $.detail.mode_mapping_actions[key]) : t(($) => $.detail.mode_mapping_unknown);
  };
  const reasonLabel = (reason: string) => {
    const key = reasons.find((item) => item === reason);
    return key ? t(($) => $.detail.mode_mapping_reasons[key]) : t(($) => $.detail.mode_mapping_unknown);
  };
  return (
    <div className="min-h-0 overflow-y-auto text-body">
      <div className="mb-3 flex items-center justify-between font-medium">
        <span>{t(($) => $.detail.mode_mapping_total)}</span>
        <span className="tabular-nums">{entries.length}</span>
      </div>
      <div className="divide-y divide-border rounded-md border border-border">
        {groups.filter((group) => group.entries.length > 0).map((group) => {
          const counts = group.key === "skip" ? group.entries.reduce<Record<string, number>>((result, entry) => {
            const reason = entry.reason || "";
            result[reason] = (result[reason] ?? 0) + 1;
            return result;
          }, {}) : {};
          return (
            <div key={group.key} className="p-2">
              <details>
                <summary className="cursor-pointer select-none">
                  <span className="inline-flex w-[calc(100%-1.25rem)] items-center justify-between gap-2 font-medium">
                    <span>{t(($) => $.detail.mode_mapping_categories[group.key])}</span>
                    <span className="tabular-nums">{group.entries.length}</span>
                  </span>
                </summary>
                <ul className="mt-2 max-h-44 overflow-y-auto border-t border-border text-caption">
                  {group.entries.map((entry, index) => (
                    <li key={index} className="break-words py-1.5">
                      <span className="font-medium">{entry.title || actionLabel(entry.action)}</span>
                      {(entry.title || entry.reason) && <div className="text-muted-foreground">{[entry.title && actionLabel(entry.action), entry.reason && reasonLabel(entry.reason)].filter(Boolean).join(" · ")}</div>}
                      {entry.target && <div className="break-all text-muted-foreground">{entry.target}</div>}
                    </li>
                  ))}
                </ul>
              </details>
              {Object.entries(counts).map(([reason, count]) => (
                <div key={reason} className="ml-4 flex justify-between gap-2 text-caption text-muted-foreground">
                  <span>{reasonLabel(reason)}</span><span>{count}</span>
                </div>
              ))}
            </div>
          );
        })}
      </div>
    </div>
  );
}
