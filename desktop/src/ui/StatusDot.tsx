export type StatusTone = "ok" | "warn" | "err" | "info" | "muted";

export interface StatusDotProps {
  tone: StatusTone;
  label: string;
  title?: string;
}

export function StatusDot({ tone, label, title }: StatusDotProps) {
  return (
    <span className="ui-status" role="status" title={title}>
      <span className={"ui-status-dot ui-status-dot--" + tone} aria-hidden="true" />
      <span className="ui-status-label">{label}</span>
    </span>
  );
}
