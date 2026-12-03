import type { ReactNode } from "react";

export type BadgeTone = "ok" | "warn" | "err" | "info" | "muted";

export interface BadgeProps {
  tone: BadgeTone;
  children: ReactNode;
  title?: string;
  className?: string;
}

export function Badge({ tone, children, title, className = "" }: BadgeProps) {
  return (
    <span className={["ui-badge", "ui-badge--" + tone, className].filter(Boolean).join(" ")} title={title}>
      {children}
    </span>
  );
}
