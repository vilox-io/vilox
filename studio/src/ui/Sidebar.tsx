import { PanelLeftClose, PanelLeftOpen, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import pkg from "../../package.json";
import { NAV_GROUP_LABELS, type PageGroup } from "../navigation";
import { StatusDot, type StatusTone } from "./StatusDot";

interface SidebarItem {
  id: string;
  label: string;
  icon: LucideIcon;
  group: PageGroup;
}

export interface SidebarProps {
  items: SidebarItem[];
  footerItems?: SidebarItem[];
  active: string;
  onNavigate: (id: string) => void;
  header: ReactNode;
  sessions?: ReactNode;
  assistant: ReactNode;
  status: { tone: StatusTone; label: string };
  onStatus: () => void;
  collapsed: boolean;
  onToggle: () => void;
}

const PRIMARY_GROUPS: PageGroup[] = ["home", "test", "debug", "capability", "conversation"];

export function Sidebar({
  items,
  footerItems = [],
  active,
  onNavigate,
  header,
  sessions,
  assistant,
  status,
  onStatus,
  collapsed,
  onToggle,
}: SidebarProps) {
  function nav(item: SidebarItem) {
    const Icon = item.icon;
    const selected = active === item.id;
    return (
      <button
        key={item.id}
        type="button"
        className={["sidebar-nav-item", selected ? "is-active" : ""].filter(Boolean).join(" ")}
        aria-current={selected ? "page" : undefined}
        aria-label={item.label}
        title={item.label}
        data-tooltip={collapsed ? item.label : undefined}
        onClick={() => onNavigate(item.id)}
      >
        <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
        {!collapsed && <span>{item.label}</span>}
      </button>
    );
  }

  return (
    <aside className={"sidebar" + (collapsed ? " is-collapsed" : "")}>
      <div className="sidebar-brand">
        <span className="brand-mark" aria-hidden="true" />
        {!collapsed && (
          <span className="sidebar-brand-copy">
            <span className="sidebar-brand-name">vilox</span>
            <span className="sidebar-brand-version">v{pkg.version}</span>
          </span>
        )}
      </div>
      <div className="sidebar-workspace">
        <div className="workspace-menu">{header}</div>
      </div>
      <nav className="sidebar-nav" aria-label="主要导航">
        {PRIMARY_GROUPS.map(group => {
          const groupItems = items.filter(item => item.group === group);
          if (!groupItems.length) return null;
          const groupLabel = NAV_GROUP_LABELS[group];
          return (
            <section
              key={group}
              className={"sidebar-nav-section sidebar-nav-section--" + group}
              aria-label={groupLabel || undefined}
            >
              {groupLabel && !collapsed && (
                <div className="sidebar-nav-section-label">{groupLabel}</div>
              )}
              {groupItems.map(item => nav(item))}
            </section>
          );
        })}
      </nav>
      {sessions}
      <div className="sidebar-footer">
        {assistant}
        <nav className="sidebar-nav sidebar-nav--footer" aria-label="设置">
          {footerItems.map(item => nav(item))}
        </nav>
        <div className="sidebar-engine">
          <button
            type="button"
            className="sidebar-engine-status"
            data-tooltip={collapsed ? status.label : undefined}
            aria-label={`${status.label}，查看引擎状态`}
            title="查看引擎状态"
            onClick={onStatus}
          >
            <StatusDot tone={status.tone} label={status.label} />
          </button>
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
