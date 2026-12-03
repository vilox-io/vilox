import type { ReactNode } from "react";
import { CircleCheck, CircleX, Info, TriangleAlert } from "lucide-react";

export type BannerTone = "ok" | "warn" | "err" | "info";

export interface BannerProps {
  tone?: BannerTone;
  action?: ReactNode;
  children: ReactNode;
  className?: string;
}

const bannerIcons = {
  ok: CircleCheck,
  warn: TriangleAlert,
  err: CircleX,
  info: Info,
} as const;

export function Banner({ tone = "info", action, children, className = "" }: BannerProps) {
  const Icon = bannerIcons[tone];
  return (
    <div
      className={["ui-banner", "ui-banner--" + tone, className].filter(Boolean).join(" ")}
      role={tone === "err" ? "alert" : "status"}
    >
      <span className="ui-banner-icon" aria-hidden="true">
        <Icon size={16} strokeWidth={1.75} />
      </span>
      <div className="ui-banner-message">{children}</div>
      {action && <div className="ui-banner-action">{action}</div>}
    </div>
  );
}
