import {
  useEffect,
  useId,
  useMemo,
  useRef,
  type CSSProperties,
  type ReactNode,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { X } from "lucide-react";

function focusableElements(node: HTMLElement) {
  const candidates = node.querySelectorAll<HTMLElement>(
    "a[href],button,textarea,input,select,summary,[tabindex],[contenteditable=true]",
  );
  return Array.from(candidates).filter(element =>
    element.tabIndex >= 0 && !element.matches(":disabled") &&
    !element.closest("[inert],[aria-hidden=true]") &&
    element.getClientRects().length > 0 && getComputedStyle(element).visibility === "visible");
}

interface ModalLayer {
  node: HTMLElement;
  close: () => void;
  prior: Element | null;
}

const layers: ModalLayer[] = [];
let previousOverflow = "";

function modalKeydown(event: KeyboardEvent) {
  const layer = layers.at(-1);
  if (!layer || event.defaultPrevented || event.isComposing) return;
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    layer.close();
    return;
  }
  if (event.key !== "Tab") return;
  const { node } = layer;
  const focusable = focusableElements(node);
  const first = focusable[0] ?? node;
  const last = focusable.at(-1) ?? node;
  const active = document.activeElement;
  if (!node.contains(active) || active === node || active === (event.shiftKey ? first : last)) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
  }
}

export function useModalBehavior(
  open: boolean,
  onClose: () => void,
  dialogRef: RefObject<HTMLElement | null>,
) {
  const close = useRef(onClose);
  close.current = onClose;
  // React autoFocus moves focus during the commit, before effects can read the opener.
  const prior = useMemo(() => open ? document.activeElement : null, [open]);

  useEffect(() => {
    const node = dialogRef.current;
    if (!open || !node) return;
    const parent = layers.at(-1);
    if (parent) {
      parent.node.inert = true;
    } else {
      previousOverflow = document.body.style.overflow;
      document.body.style.overflow = "hidden";
      document.addEventListener("keydown", modalKeydown);
    }
    const layer = { node, prior, close: () => close.current() };
    layers.push(layer);
    const frame = requestAnimationFrame(() => {
      if (layers.at(-1) !== layer || node.contains(document.activeElement)) return;
      const focusable = focusableElements(node);
      const initial = focusable.find(element => element.hasAttribute("autofocus")) ??
        focusable.find(element => !element.classList.contains("ui-overlay-close")) ??
        focusable[0] ?? node;
      initial.focus();
    });

    return () => {
      cancelAnimationFrame(frame);
      const index = layers.indexOf(layer);
      layers.splice(index, 1);
      const child = layers[index];
      if (child) {
        child.prior = layer.prior;
        return;
      }
      const parent = layers.at(-1);
      if (parent) {
        parent.node.inert = false;
      } else {
        document.removeEventListener("keydown", modalKeydown);
        document.body.style.overflow = previousOverflow;
      }
      if (!node.isConnected) {
        const opener = layer.prior;
        const target = opener instanceof HTMLElement && opener.isConnected && !opener.matches(":disabled")
          ? opener : parent?.node;
        target?.focus();
      }
    };
  }, [open, dialogRef, prior]);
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
