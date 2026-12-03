import type { ReactNode } from "react";

export interface CardProps {
  title?: ReactNode;
  actions?: ReactNode;
  padding?: "md" | "none";
  children: ReactNode;
  className?: string;
}

export function Card({ title, actions, padding = "md", children, className = "" }: CardProps) {
  return (
    <section className={["ui-card", "ui-card--padding-" + padding, className].filter(Boolean).join(" ")}>
      {(title || actions) && (
        <header className="ui-card-header">
          {title && <div className="ui-card-title">{title}</div>}
          {actions && <div className="ui-card-actions">{actions}</div>}
        </header>
      )}
      <div className="ui-card-body">{children}</div>
    </section>
  );
}
