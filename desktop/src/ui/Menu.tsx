import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from "react";

export interface MenuItem {
  label: ReactNode;
  onSelect: () => void;
  danger?: boolean;
  disabledReason?: string;
}

export interface MenuProps {
  trigger: ReactNode;
  items: MenuItem[];
  ariaLabel?: string;
}

export function Menu({ trigger, items, ariaLabel = "更多操作" }: MenuProps) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const root = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  function firstEnabled() {
    return items.findIndex(item => !item.disabledReason);
  }

  function openMenu(index = firstEnabled()) {
    setActiveIndex(Math.max(index, 0));
    setOpen(true);
  }

  function closeMenu(restoreFocus = false) {
    setOpen(false);
    if (restoreFocus) requestAnimationFrame(() => triggerRef.current?.focus());
  }

  function choose(index: number) {
    const item = items[index];
    if (!item || item.disabledReason) return;
    closeMenu(true);
    item.onSelect();
  }

  function move(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      closeMenu(true);
      return;
    }
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    const enabled = items.map((item, index) => item.disabledReason ? -1 : index).filter(index => index >= 0);
    if (!enabled.length) return;
    let position = enabled.indexOf(activeIndex);
    if (position < 0) position = 0;
    if (event.key === "ArrowDown") position = (position + 1) % enabled.length;
    else if (event.key === "ArrowUp") position = (position - 1 + enabled.length) % enabled.length;
    else if (event.key === "Home") position = 0;
    else position = enabled.length - 1;
    const next = enabled[position];
    setActiveIndex(next);
    itemRefs.current[next]?.focus();
  }

  useEffect(() => {
    if (!open) return;
    function pointerdown(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    }
    function keydown(event: globalThis.KeyboardEvent) {
      if (event.key !== "Escape") return;
      event.preventDefault();
      setOpen(false);
      requestAnimationFrame(() => triggerRef.current?.focus());
    }
    document.addEventListener("pointerdown", pointerdown);
    document.addEventListener("keydown", keydown);
    const frame = requestAnimationFrame(() => itemRefs.current[activeIndex]?.focus());
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("pointerdown", pointerdown);
      document.removeEventListener("keydown", keydown);
    };
  }, [open, activeIndex]);

  return (
    <div className="ui-menu" ref={root}>
      <button
        ref={triggerRef}
        type="button"
        className="ui-menu-trigger"
        aria-label={ariaLabel}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => open ? closeMenu() : openMenu()}
        onKeyDown={event => {
          if (event.key === "ArrowDown") {
            event.preventDefault();
            openMenu();
          } else if (event.key === "Escape") {
            closeMenu();
          }
        }}
      >
        {trigger}
      </button>
      {open && (
        <div className="ui-menu-popover" role="menu" onKeyDown={move}>
          {items.map((item, index) => (
            <button
              key={index}
              ref={element => { itemRefs.current[index] = element; }}
              type="button"
              role="menuitem"
              className={[
                "ui-menu-item",
                item.danger ? "is-danger" : "",
                index === activeIndex ? "is-active" : "",
              ].filter(Boolean).join(" ")}
              tabIndex={index === activeIndex ? 0 : -1}
              disabled={Boolean(item.disabledReason)}
              title={item.disabledReason}
              onClick={() => choose(index)}
              onFocus={() => setActiveIndex(index)}
            >
              {item.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
