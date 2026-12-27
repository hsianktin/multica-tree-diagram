"use client";

import { useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, FileCode2, FileImage, FileText } from "lucide-react";
import type { ProjectFilePin } from "@multica/core/api/schemas";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

function version(pin: ProjectFilePin) {
  return pin.attachment_id ?? pin.path;
}

export function PreviewTabs({ pins, selected, select }: {
  pins: ProjectFilePin[];
  selected: string;
  select: (label: string) => void;
}) {
  const { t } = useT("projects");
  const strip = useRef<HTMLDivElement>(null);
  const [capacity, setCapacity] = useState(Infinity);
  useLayoutEffect(() => {
    const row = strip.current;
    if (!row || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setCapacity(Math.max(1, Math.floor(entry.contentRect.width / 106)));
    });
    observer.observe(row);
    return () => observer.disconnect();
  }, []);
  // Shift only when the selected file would drop out of the visible range.
  // The picker always lists all files, including off-screen revisions.
  const index = pins.findIndex(pin => pin.label === selected);
  const start = Math.max(0, index - capacity + 1);
  const visible = pins.slice(start, start + capacity);
  const [seen, setSeen] = useState(() => new Map(pins.map(pin => [pin.label, version(pin)])));
  useLayoutEffect(() => {
    const active = pins.find(pin => pin.label === selected);
    if (active) setSeen(previous => {
      const labels = new Set(pins.map(pin => pin.label));
      const next = new Map([...previous].filter(([label]) => labels.has(label)));
      next.set(selected, version(active));
      return next;
    });
  }, [pins, selected]);

  return (
    <div className="flex min-w-0 flex-1 items-center">
      <div ref={strip} className="flex min-w-0 flex-1 gap-0.5"
        onKeyDown={event => {
          const buttons = Array.from(event.currentTarget.querySelectorAll("button"));
          const i = buttons.indexOf(event.target as HTMLButtonElement);
          const index = ({ ArrowLeft: (i + buttons.length - 1) % buttons.length,
            ArrowRight: (i + 1) % buttons.length, Home: 0, End: buttons.length - 1 } as Record<string, number>)[event.key];
          if (i < 0 || index === undefined) return;
          event.preventDefault();
          buttons[index]?.focus();
        }}>
        {visible.map(pin => {
          const { label } = pin;
          const name = pin.path || pin.filename;
          const Icon = /\.html?$/i.test(name) ? FileCode2 : /\.(png|webp|gif|jpe?g)$/i.test(name) ? FileImage : FileText;
          const active = selected === label;
          const changed = !active && seen.get(label) !== version(pin);
          return (
            <button key={label} type="button" aria-pressed={active} aria-label={label}
              title={label === name ? t(($) => $.files.pinned) + " · " + label : label + " · " + name}
              className={cn("flex h-8 min-w-0 max-w-44 items-center gap-1.5 rounded-md px-2 text-caption outline-offset-[-2px] pointer-coarse:h-11",
                active ? "bg-muted font-medium text-foreground" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground")}
              onClick={() => select(label)}>
              <Icon className="size-3.5 shrink-0" />
              <span className="truncate">{label.split("/").pop() || label}</span>
              {changed && <span className="size-1.5 shrink-0 rounded-full bg-primary" title={t(($) => $.files.updated)} />}
            </button>
          );
        })}
      </div>
      {pins.length > 1 && (
        <label className="relative flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted focus-within:ring-2 pointer-coarse:size-11">
          <ChevronDown className="size-4" />
          {pins.some(pin => !visible.includes(pin) && seen.get(pin.label) !== version(pin)) &&
            <span className="absolute top-1 right-1 size-1.5 rounded-full bg-primary" />}
          <select className="absolute inset-0 w-full cursor-pointer opacity-0" value={selected}
            aria-label={t(($) => $.files.pinned)} onChange={event => select(event.target.value)}>
            {pins.map(pin => <option key={pin.label} value={pin.label}>
              {seen.get(pin.label) !== version(pin) ? "• " : ""}{pin.label}
            </option>)}
          </select>
        </label>
      )}
    </div>
  );
}
