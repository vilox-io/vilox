import { useId, useRef, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";
import { useModalBehavior } from "./Drawer";

export interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  footer?: ReactNode;
  closeDisabledReason?: string;
  children: ReactNode;
}

export function Dialog({ open, onClose, title, footer, closeDisabledReason, children }: DialogProps) {
  const titleId = useId();
  const closeReasonId = useId();
  const ref = useRef<HTMLDivElement>(null);
  const close = () => {
    if (closeDisabledReason) return;
    onClose();
  };
  useModalBehavior(open, close, ref);
  if (!open) return null;
  return createPortal(
    <div className="ui-overlay ui-overlay--dialog" onClick={event => {
      if (event.target === event.currentTarget) close();
    }}>
      <div
        className="ui-dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        ref={ref}
        tabIndex={-1}
      >
        <header className="ui-dialog-header">
          <h2 id={titleId}>{title}</h2>
          {closeDisabledReason && <span id={closeReasonId} className="ui-button-reason">{closeDisabledReason}</span>}
          <button
            type="button"
            className="ui-overlay-close"
            aria-label="关闭对话框"
            aria-describedby={closeDisabledReason ? closeReasonId : undefined}
            title={closeDisabledReason}
            disabled={Boolean(closeDisabledReason)}
            onClick={close}
          >
            <X size={16} strokeWidth={1.75} />
          </button>
        </header>
        <div className="ui-dialog-content">{children}</div>
        {footer && <footer className="ui-dialog-footer">{footer}</footer>}
      </div>
    </div>,
    document.body,
  );
}
