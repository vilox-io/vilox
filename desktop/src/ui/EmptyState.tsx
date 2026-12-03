import type { ReactNode } from "react";
import { Inbox } from "lucide-react";

export interface EmptyStateProps {
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
}

export function EmptyState({ icon = <Inbox size={32} strokeWidth={1.75} />, title, description, action }: EmptyStateProps) {
  return (
    <div className="ui-empty-state">
      <div className="ui-empty-icon" aria-hidden="true">{icon}</div>
      <strong>{title}</strong>
      {description && <p>{description}</p>}
      {action && <div className="ui-empty-action">{action}</div>}
    </div>
  );
}
