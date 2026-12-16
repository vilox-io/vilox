import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from "react";
import { Search, Settings2 } from "lucide-react";

export interface MenuItem {
  label: ReactNode;
  onSelect: () => void;
  keywords?: string;
  className?: string;
  manage?: () => void;
  manageLabel?: string;
  danger?: boolean;
  disabledReason?: string;
}

export interface MenuSearch {
  placeholder: string;
  emptyLabel: string;
}

export interface MenuProps {
  trigger: ReactNode;
  items: MenuItem[];
  ariaLabel?: string;
  search?: MenuSearch;
  onOpen?: () => void;
}

function textOf(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(textOf).join("");
  if (node && typeof node === "object" && "props" in node) {
    return textOf((node as { props?: { children?: ReactNode } }).props?.children);
  }
  return "";
}

export function Menu({ trigger, items, ariaLabel = "更多操作", search, onOpen }: MenuProps) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [query, setQuery] = useState("");
  const root = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const manageRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const needle = query.trim().toLowerCase();
  const indexed = items.map((item, index) => ({ item, index }));
  const visible = search && needle
    ? indexed.filter(({ item }) => (item.keywords ?? textOf(item.label)).toLowerCase().includes(needle))
    : indexed;
  const enabled = visible.filter(({ item }) => !item.disabledReason);

  function firstEnabled() {
    return enabled[0]?.index ?? 0;
  }

  function openMenu(index = firstEnabled()) {
    onOpen?.();
    setActiveIndex(Math.max(index, 0));
    setOpen(true);
  }

  function closeMenu(restoreFocus = false) {
    setOpen(false);
    setQuery("");
    if (restoreFocus) requestAnimationFrame(() => triggerRef.current?.focus());
  }

  function choose(index: number) {
    const item = items[index];
    if (!item || item.disabledReason) return;
    closeMenu(true);
    item.onSelect();
  }

  function manage(index: number) {
    const item = items[index];
    if (!item?.manage || item.disabledReason) return;
    closeMenu(true);
    item.manage();
  }

  function move(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      closeMenu(true);
      return;
    }
    if (event.key === "Enter" && event.target === searchRef.current) {
      event.preventDefault();
      choose(activeIndex);
      return;
    }
    if ((event.key === "Home" || event.key === "End") && event.target === searchRef.current) return;
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    if (!enabled.length) return;
    const visibleIndexes = enabled.map(({ index }) => index);
    let next: number;
    if (event.target === searchRef.current) {
      next = event.key === "ArrowUp" || event.key === "End"
        ? visibleIndexes[visibleIndexes.length - 1]
        : visibleIndexes[0];
    } else {
      let position = visibleIndexes.indexOf(activeIndex);
      if (position < 0) position = event.key === "ArrowUp" ? 1 : -1;
      if (event.key === "ArrowDown") position = (position + 1) % enabled.length;
      else if (event.key === "ArrowUp") position = (position - 1 + enabled.length) % enabled.length;
      else if (event.key === "Home") position = 0;
      else position = enabled.length - 1;
      next = visibleIndexes[position];
    }
    setActiveIndex(next);
    itemRefs.current[next]?.focus();
  }

  useEffect(() => {
    if (!open) setQuery("");
  }, [open]);

  useEffect(() => {
    if (!open) return;
    if (!enabled.some(({ index }) => index === activeIndex)) {
      setActiveIndex(enabled[0]?.index ?? -1);
    }
  }, [open, query, items]);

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
    const frame = requestAnimationFrame(() => {
      if (search) searchRef.current?.focus();
      else itemRefs.current[activeIndex]?.focus();
    });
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
          {search && (
            <div className="ui-menu-search">
              <Search size={13} strokeWidth={1.75} aria-hidden="true" />
              <input
                ref={searchRef}
                type="search"
                value={query}
                placeholder={search.placeholder}
                aria-label={search.placeholder}
                autoComplete="off"
                spellCheck={false}
                onChange={event => setQuery(event.target.value)}
              />
            </div>
          )}
          {search && !visible.length && (
            <div className="ui-menu-empty">{search.emptyLabel}</div>
          )}
          {visible.map(({ item, index }) => (
            <div className={["ui-menu-row", item.className ?? ""].filter(Boolean).join(" ")} key={index}>
              <button
                ref={element => { itemRefs.current[index] = element; }}
                type="button"
                role="menuitem"
                className={[
                  "ui-menu-item",
                  item.danger ? "is-danger" : "",
                  index === activeIndex ? "is-active" : "",
                ].filter(Boolean).join(" ")}
                tabIndex={index === activeIndex && !item.disabledReason ? 0 : -1}
                disabled={Boolean(item.disabledReason)}
                title={item.disabledReason}
                onClick={() => choose(index)}
                onFocus={() => setActiveIndex(index)}
                onKeyDown={event => {
                  if (event.key !== "ArrowRight" || !item.manage) return;
                  event.preventDefault();
                  manageRefs.current[index]?.focus();
                }}
              >
                {item.label}
              </button>
              {item.manage && (
                <button
                  ref={element => { manageRefs.current[index] = element; }}
                  type="button"
                  className="ui-menu-manage"
                  aria-label={item.manageLabel ?? "管理"}
                  title={item.manageLabel ?? "管理"}
                  disabled={Boolean(item.disabledReason)}
                  onClick={event => {
                    event.stopPropagation();
                    manage(index);
                  }}
                  onKeyDown={event => {
                    if (event.key !== "ArrowLeft") return;
                    event.preventDefault();
                    itemRefs.current[index]?.focus();
                  }}
                >
                  <Settings2 size={13} strokeWidth={1.75} aria-hidden="true" />
                  <span>管理</span>
                </button>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
