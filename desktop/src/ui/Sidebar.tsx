import { PanelLeftClose, PanelLeftOpen, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { StatusDot, type StatusTone } from "./StatusDot";

export interface SidebarItem {
  id: string;
  label: string;
  icon: LucideIcon;
}

export interface SidebarProps {
  items: SidebarItem[];
  footerItems?: SidebarItem[];
  active: string;
  onNavigate: (id: string) => void;
  header: ReactNode;
  status: { tone: StatusTone; label: string };
  collapsed: boolean;
  onToggle: () => void;
}

export function Sidebar({
  items,
  footerItems = [],
  active,
  onNavigate,
  header,
  status,
  collapsed,
  onToggle,
}: SidebarProps) {
  function nav(item: SidebarItem, compact = false) {
    const Icon = item.icon;
    const selected = active === item.id;
    return (
      <button
        key={item.id}
        type="button"
        className={["sidebar-nav-item", compact ? "sidebar-nav-item--compact" : "", selected ? "is-active" : ""].filter(Boolean).join(" ")}
        aria-current={selected ? "page" : undefined}
        aria-label={collapsed ? item.label : undefined}
        title={collapsed ? item.label : undefined}
        onClick={() => onNavigate(item.id)}
      >
        <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
        {!collapsed && <span>{item.label}</span>}
      </button>
    );
  }

  return (
    <aside className={"sidebar" + (collapsed ? " is-collapsed" : "")}>
      <div className="sidebar-titlebar" data-tauri-drag-region aria-hidden="true" />
      <div className="sidebar-head">
        <div className="sidebar-workspace">{header}</div>
      </div>
      <nav className="sidebar-nav" aria-label="主要导航">
        {items.map(item => nav(item))}
      </nav>
      <div className="sidebar-footer">
        <nav className="sidebar-nav sidebar-nav--footer" aria-label="设置与插件">
          {footerItems.map(item => nav(item))}
        </nav>
        <div className="sidebar-engine">
          <StatusDot tone={status.tone} label={status.label} />
          <button
            type="button"
            className="sidebar-collapse"
            aria-label={collapsed ? "展开侧栏" : "收起侧栏"}
            title={collapsed ? "展开侧栏（⌘\\）" : "收起侧栏（⌘\\）"}
            onClick={onToggle}
          >
            {collapsed
              ? <PanelLeftOpen size={16} strokeWidth={1.75} />
              : <PanelLeftClose size={16} strokeWidth={1.75} />}
          </button>
        </div>
      </div>
    </aside>
  );
}
