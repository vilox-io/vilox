import { useEffect, useState } from "react";
import { Check, ChevronDown, Unplug, X } from "lucide-react";
import { StudioProvider, useStudio } from "./StudioContext";
import { PRIMARY_PAGES, SECONDARY_PAGES, type Page } from "./navigation";
import { Home } from "./features/Home";
import { useHomeSessions } from "./features/home/useHomeSessions";
import { SidebarSessions } from "./features/home/SidebarSessions";
import { Devices } from "./features/Devices";
import { Cases } from "./features/Cases";
import { Runs } from "./features/Runs";
import { Network } from "./features/Network";
import { PluginCenter } from "./features/Plugins";
import { Settings } from "./features/Settings";
import { Resources } from "./features/resources/Resources";
import {
  Button,
  Dialog,
  Field,
  Input,
  Menu,
  Sidebar,
  Toaster,
} from "./ui";

function lastPathSegment(path: string) {
  return path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? "";
}

function WorkspaceMenu({ onCreate }: { onCreate: () => void }) {
  const { workspaces, workspace, workspaceInfo, chooseWorkspace, online } = useStudio();
  return (
    <div className="workspace-menu">
      <Menu
        ariaLabel="切换工作区"
        trigger={
          <>
            <span className="workspace-trigger-mark" aria-hidden="true">
              {(workspaceInfo?.name ?? "工").slice(0, 1)}
            </span>
            <span className="workspace-trigger-copy">
              <span className="workspace-trigger-label">{workspaceInfo?.name ?? "工作区"}</span>
            </span>
            <ChevronDown className="workspace-trigger-chevron" size={14} strokeWidth={1.75} />
          </>
        }
        items={[
          ...workspaces.map(item => {
            const pathLabel = lastPathSegment(item.root);
            return {
              label: (
                <span className="workspace-menu-option">
                  <span className="workspace-menu-check">
                    {workspace === item.workspaceId && <Check size={16} strokeWidth={1.75} />}
                  </span>
                  <span className="workspace-menu-copy">
                    <span>{item.name}</span>
                    {pathLabel && pathLabel.toLowerCase() !== item.name.toLowerCase() && (
                      <small>{pathLabel}</small>
                    )}
                  </span>
                </span>
              ),
              onSelect: () => chooseWorkspace(item.workspaceId),
            };
          }),
          {
            label: "新建工作区",
            onSelect: onCreate,
            disabledReason: online ? undefined : "引擎未连接",
          },
        ]}
      />
    </div>
  );
}

function StudioShell() {
  const studio = useStudio();
  const homeSessions = useHomeSessions();
  const [collapsed, setCollapsed] = useState(
    () => localStorage.getItem("vilox.sidebar.collapsed") === "true",
  );
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [root, setRoot] = useState("");

  useEffect(() => {
    localStorage.setItem("vilox.sidebar.collapsed", String(collapsed));
  }, [collapsed]);

  useEffect(() => {
    const key = (event: KeyboardEvent) => {
      if (!event.metaKey || event.key !== "\\") return;
      event.preventDefault();
      setCollapsed(current => !current);
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, []);

  function openCreate() {
    setName("");
    setRoot("");
    setCreating(true);
  }

  const engineTone = studio.connection === "connecting" ? "warn" : studio.online ? "ok" : "err";
  const engineLabel = studio.connection === "connecting" ? "连接中" : studio.online ? "已连接" : "未连接";

  function content() {
    switch (studio.page) {
      case "devices": return <Devices initialDeviceId={studio.route.deviceId} />;
      case "cases": return <Cases />;
      case "runs": return <Runs />;
      case "resources": return <Resources />;
      case "network": return <Network />;
      case "plugins": return <PluginCenter />;
      case "settings": return <Settings tab={studio.route.settingsTab} />;
      default: return <Home controller={homeSessions} onCreateWorkspace={openCreate} />;
    }
  }

  return (
    <div className="app">
      <Sidebar
        items={PRIMARY_PAGES.map(page => ({
          id: page.id,
          label: page.label,
          icon: page.icon,
          group: page.group,
        }))}
        footerItems={SECONDARY_PAGES.map(page => ({
          id: page.id,
          label: page.label,
          icon: page.icon,
          group: page.group,
        }))}
        active={studio.page}
        onNavigate={id => studio.navigate(id as Page)}
        header={<WorkspaceMenu onCreate={openCreate} />}
        sessions={collapsed ? undefined : <SidebarSessions controller={homeSessions} />}
        status={{ tone: engineTone, label: `Engine ${engineLabel}` }}
        collapsed={collapsed}
        onToggle={() => setCollapsed(current => !current)}
      />
      <section className="shell">
        <main>
          <div className="shell-main">
            <div className="shell-alerts">
              {!studio.online && (
                <div className="engine-offline-bar" role="status">
                  <Unplug size={14} strokeWidth={1.75} aria-hidden="true" />
                  <span className="engine-offline-text">
                    {studio.connection === "connecting"
                      ? "正在连接引擎…"
                      : "引擎按需启动。连接失败时可运行 vilox engine status 查看实例状态，或运行 vilox service status 检查登录服务。"}
                  </span>
                  <button
                    type="button"
                    className="engine-offline-action"
                    disabled={studio.connection === "connecting"}
                    onClick={studio.reconnect}
                  >
                    重新连接
                  </button>
                </div>
              )}
              {studio.error && (
                <div className="error-banner" role="alert">
                  <span>{studio.error}</span>
                  <button aria-label="关闭错误" onClick={() => studio.setError("")}>
                    <X size={16} strokeWidth={1.75} />
                  </button>
                </div>
              )}
            </div>
            <div className="shell-page">{content()}</div>
          </div>
        </main>
      </section>
      <Dialog
        open={creating}
        title="新建工作区"
        onClose={() => setCreating(false)}
        footer={
          <>
            <Button variant="secondary" onClick={() => setCreating(false)}>取消</Button>
            <Button
              variant="primary"
              type="submit"
              form="workspace-create"
              disabledReason={!studio.online ? "引擎未连接" : studio.busy ? "正在创建工作区" : !root.trim() ? "请选择目录" : undefined}
            >
              创建工作区
            </Button>
          </>
        }
      >
        <form
          id="workspace-create"
          className="form-stack"
          onSubmit={event => {
            event.preventDefault();
            if (!root.trim() || studio.busy) return;
            const fallbackName = lastPathSegment(root);
            void studio.createWorkspace(root.trim(), name.trim() || fallbackName).then(value => {
              if (!value) return;
              setCreating(false);
              studio.navigate("settings", { settingsTab: "workspace" });
            });
          }}
        >
          <Field label="名称" hint="显示在侧栏的工作区切换里。">
            <Input value={name} onChange={event => setName(event.target.value)} placeholder={lastPathSegment(root) || "例如：我的项目"} autoFocus />
          </Field>
          <div className="ui-field settings-path-field">
            <label className="ui-field-label" htmlFor="workspace-root">目录</label>
            <span className="settings-path-row">
              <Input
                id="workspace-root"
                value={root}
                onChange={event => setRoot(event.target.value)}
                placeholder="/Users/you/project"
              />
            </span>
            <span className="ui-field-hint">用例、Mock 和运行记录都保存在这个目录。</span>
          </div>
        </form>
      </Dialog>
      <Toaster />
    </div>
  );
}

export function App() {
  return (
    <StudioProvider>
      <StudioShell />
    </StudioProvider>
  );
}
