import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from "react";
import { Search, Settings2 } from "lucide-react";

export interface MenuItem {
  id?: string;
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
  const [activeKey, setActiveKey] = useState<string | number>();
  const [query, setQuery] = useState("");
  const root = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const manageRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const needle = query.trim().toLowerCase();
  const indexed = items.map((item, index) => ({ item, index, key: item.id ?? index }));
  const visible = search && needle
    ? indexed.filter(({ item }) => (item.keywords ?? textOf(item.label)).toLowerCase().includes(needle))
    : indexed;
  const enabled = visible.filter(({ item }) => !item.disabledReason);

  const active = enabled.find(row => row.key === activeKey);
  const activeIndex = (active ?? enabled[0])?.index ?? -1;

  function openMenu() {
    onOpen?.();
    setActiveKey(enabled[0]?.key);
    setOpen(true);
  }

  function closeMenu(restoreFocus = false) {
    setOpen(false);
    setQuery("");
    if (restoreFocus) triggerRef.current?.focus();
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
    itemRefs.current[next]?.focus();
  }

  useLayoutEffect(() => {
    if (!open) return;
    const target = searchRef.current ?? itemRefs.current[activeIndex] ?? triggerRef.current;
    target?.focus();
  }, [open]);

  useLayoutEffect(() => {
    if (!open) return;
    if (!active) setActiveKey(enabled[0]?.key);
    const focused = document.activeElement;
    if (focused === document.body || focused?.matches(":disabled")) {
      const item = itemRefs.current[activeIndex];
      const target = (active && item) || searchRef.current || item || triggerRef.current;
      target?.focus();
    }
  }, [open, items, query, search]);

  useEffect(() => {
    if (!open) return;
    function pointerdown(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) closeMenu();
    }
    document.addEventListener("pointerdown", pointerdown);
    return () => document.removeEventListener("pointerdown", pointerdown);
  }, [open]);

  return (
    <div className="ui-menu" ref={root} onBlur={event => {
      if (open && event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) closeMenu();
    }}>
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
          } else if (open && event.key === "Escape") {
            event.preventDefault();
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
          {visible.map(({ item, index, key }) => (
            <div className={["ui-menu-row", item.className ?? ""].filter(Boolean).join(" ")} key={typeof key === "string" ? `item:${key}` : key}>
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
                onFocus={() => setActiveKey(key)}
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
                  onFocus={() => setActiveKey(key)}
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
