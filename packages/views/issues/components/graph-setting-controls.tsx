"use client";

import { Slider } from "@multica/ui/components/ui/slider";

export function SliderRow({
  label,
  value,
  range,
  display,
  onChange,
}: {
  label: string;
  value: number;
  range: { min: number; max: number; step: number };
  display?: string;
  onChange: (value: number) => void;
}) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between text-body">
        <span>{label}</span>
        {display && <span className="text-caption tabular-nums text-muted-foreground">{display}</span>}
      </div>
      <Slider
        value={[value]}
        min={range.min}
        max={range.max}
        step={range.step}
        aria-label={label}
        onValueChange={(next) => onChange((Array.isArray(next) ? next[0] : next) ?? value)}
      />
    </div>
  );
}
