import {
  useEffect,
  useId,
  useRef,
  type CSSProperties,
  type ReactNode,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";

const focusableSelector = [
  "a[href]",
  "button:not([disabled])",
  "textarea:not([disabled])",
  "input:not([disabled])",
  "select:not([disabled])",
  "[tabindex]:not([tabindex='-1'])",
].join(",");

function focusableElements(node: HTMLElement | null) {
  if (!node) return [];
  return Array.from(node.querySelectorAll<HTMLElement>(focusableSelector))
    .filter(element => !element.hasAttribute("hidden") && element.getAttribute("aria-hidden") !== "true");
}

export function useModalBehavior(
  open: boolean,
  onClose: () => void,
  dialogRef: RefObject<HTMLElement | null>,
) {
  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    if (!open) return;
    const prior = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const node = dialogRef.current;
    const focusable = focusableElements(node);
    const initial = node?.querySelector<HTMLElement>("[autofocus]") ??
      focusable.find(element => !element.classList.contains("ui-overlay-close")) ??
      focusable[0] ??
      node;
    const frame = requestAnimationFrame(() => {
      if (!node?.contains(document.activeElement)) initial?.focus();
    });

    function keydown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        event.preventDefault();
        close.current();
        return;
      }
      if (event.key !== "Tab") return;
      const focusable = focusableElements(dialogRef.current);
      if (!focusable.length) {
        event.preventDefault();
        dialogRef.current?.focus();
        return;
      }
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active = document.activeElement;
      if (event.shiftKey && (active === first || !dialogRef.current?.contains(active))) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (active === last || !dialogRef.current?.contains(active))) {
        event.preventDefault();
        first.focus();
      }
    }

    document.addEventListener("keydown", keydown);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("keydown", keydown);
      document.body.style.overflow = previousOverflow;
      if (prior?.isConnected) prior.focus();
    };
  }, [open, dialogRef]);
}

export interface DrawerProps {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  width?: number | string;
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function Drawer({ open, onClose, title, width = 480, footer, children, className }: DrawerProps) {
  const titleId = useId();
  const ref = useRef<HTMLElement>(null);
  useModalBehavior(open, onClose, ref);
  if (!open) return null;
  const style = {
    "--ui-drawer-width": typeof width === "number" ? `${width}px` : width,
  } as CSSProperties;
  return createPortal(
    <div className="ui-overlay ui-overlay--drawer" onClick={event => {
      if (event.target === event.currentTarget) onClose();
    }}>
      <aside
        className={"ui-drawer" + (className ? " " + className : "")}
        style={style}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        ref={ref}
        tabIndex={-1}
      >
        <header className="ui-drawer-header">
          <h2 id={titleId}>{title}</h2>
          <button type="button" className="ui-overlay-close" aria-label="关闭抽屉" onClick={onClose}>
            <X size={16} strokeWidth={1.75} />
          </button>
        </header>
        <div className="ui-drawer-content">{children}</div>
        {footer && <footer className="ui-drawer-footer">{footer}</footer>}
      </aside>
    </div>,
    document.body,
  );
}
