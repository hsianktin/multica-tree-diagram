import type { ComponentType, ReactNode } from "react";
import { cn } from "@multica/ui/lib/utils";

/** Full-width control above a timeline that brings in older content. */
export function TimelineBar({
  icon: Icon,
  iconClassName,
  disabled,
  onClick,
  children,
}: {
  icon: ComponentType<{ className?: string }>;
  iconClassName?: string;
  disabled?: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      className="mb-3 flex w-full items-center gap-2.5 rounded-md bg-muted/45 px-3 py-2.5 text-left text-body text-muted-foreground transition-colors enabled:cursor-pointer enabled:hover:bg-muted"
    >
      <Icon className={cn("size-3.5 shrink-0", iconClassName)} />
      <span className="truncate">{children}</span>
    </button>
  );
}
