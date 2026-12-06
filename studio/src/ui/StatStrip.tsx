import type { ReactNode } from "react";

export type StatTone = "ok" | "warn" | "err" | "info" | "muted";

export interface StatItem {
  label: string;
  value: ReactNode;
  tone?: StatTone;
}

export interface StatStripProps {
  items: StatItem[];
  ariaLabel?: string;
  className?: string;
}

export function StatStrip({ items, ariaLabel, className = "" }: StatStripProps) {
  return (
    <dl className={["ui-stat-strip", className].filter(Boolean).join(" ")} aria-label={ariaLabel}>
      {items.map(item => (
        <div className="ui-stat" key={item.label}>
          <dt>{item.label}</dt>
          <dd className={item.tone ? "ui-stat-value--" + item.tone : undefined}>{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}
