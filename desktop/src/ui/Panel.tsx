import type { ReactNode } from "react";

export interface PanelProps {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  padding?: "md" | "none";
  className?: string;
}

export function Panel({
  title,
  description,
  actions,
  children,
  padding = "md",
  className = "",
}: PanelProps) {
  return (
    <section className={["ui-panel", "ui-panel--padding-" + padding, className].filter(Boolean).join(" ")}>
      {(title || description || actions) && (
        <header className="ui-panel-header">
          <div className="ui-panel-heading">
            {title && <h2 className="ui-panel-title">{title}</h2>}
            {description && <p className="ui-panel-description">{description}</p>}
          </div>
          {actions && <div className="ui-panel-actions">{actions}</div>}
        </header>
      )}
      <div className="ui-panel-body">{children}</div>
    </section>
  );
}
