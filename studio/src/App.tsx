import { useEffect, useState } from "react";
import { Check, ChevronDown, FolderSearch, PanelsTopLeft, MessageSquare, PackageOpen, Puzzle, Unplug, X } from "lucide-react";
import { StudioProvider, useStudio } from "./StudioContext";
import { PRIMARY_PAGES, SECONDARY_PAGES, type Page } from "./navigation";
import { Home } from "./features/Home";
import { useHomeSessions } from "./features/home/useHomeSessions";
import { SidebarSessions } from "./features/home/SidebarSessions";
import { AskVilox } from "./features/home/AskVilox";
import { Devices } from "./features/Devices";
import { Cases } from "./features/Cases";
import { Runs } from "./features/Runs";
import { Network } from "./features/Network";
import { PluginUIProvider, usePinnedPluginPages } from "./features/plugins/PluginActions";
import { Extensions } from "./features/Extensions";
import { Settings } from "./features/Settings";
import {
  Button,
  Dialog,
  EmptyState,
  Field,
  Input,
  Menu,
  SegmentedControl,
  Sidebar,
  Toaster,
} from "./ui";

type WorkspaceCreateMode = "managed" | "directory" | "example";

const LAB_EXAMPLE_RELEASE_URL = "https://github.com/vilox-io/vilox-lab/releases/latest";

function lastPathSegment(path: string) {
  return path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? "";
}

function WorkspaceMenu({ onCreate }: { onCreate: () => void }) {
  const { workspaces, workspace, workspaceInfo, chooseWorkspace, navigate, online, refreshWorkspaces, setError } = useStudio();
  const manageAll = () => navigate("settings", { settingsTab: "workspace" });
  const itemCount = workspaces.length + 2;
  return (
    <div className="workspace-menu">
      <Menu
        ariaLabel="切换工作区"
        onOpen={() => {
          if (online) void refreshWorkspaces().catch(reason => {
            setError(reason instanceof Error ? reason.message : "读取工作区失败");
          });
        }}
        search={itemCount > 4 ? { placeholder: "搜索工作区", emptyLabel: "没有匹配的工作区" } : undefined}
        trigger={
          <>
            <span className="workspace-trigger-mark" aria-hidden="true">
              {(workspaceInfo?.name ?? "工").slice(0, 1)}
            </span>
            <span className="workspace-trigger-copy">
              <span className="workspace-trigger-label">{workspaceInfo?.name ?? "选择工作区"}</span>
            </span>
            <ChevronDown className="workspace-trigger-chevron" size={14} strokeWidth={1.75} />
          </>
        }
        items={[
          ...workspaces.map(item => {
            const duplicate = workspaces.some(other => other.workspaceId !== item.workspaceId && other.name === item.name);
            const pathLabel = duplicate ? item.root : item.managed ? "" : lastPathSegment(item.root);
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
              keywords: `${item.name} ${pathLabel} ${item.root}`,
              onSelect: () => chooseWorkspace(item.workspaceId),
              manage: () => navigate("settings", { settingsTab: "workspace", workspaceId: item.workspaceId }),
            };
          }),
          {
            label: "新建工作区",
            onSelect: onCreate,
            className: "workspace-menu-new",
            disabledReason: online ? undefined : "引擎未连接",
          },
          {
            label: "管理工作区",
            onSelect: manageAll,
            className: "workspace-menu-manage-all",
          },
        ]}
      />
    </div>
  );
}

function WorkspaceShell() {
  const { workspace } = useStudio();
  return <StudioShell key={workspace} />;
}

function StudioShell() {
  const studio = useStudio();
  const homeSessions = useHomeSessions();
  const [sessionsOpen, setSessionsOpen] = useState(false);
  const pinnedPages = usePinnedPluginPages();
  const activePin = pinnedPages.find(item => item.id === studio.route.pluginPage);
  const activePage = activePin ? activePin.id
    : studio.page === "extensions" && studio.route.extensionTab === "resources" ? "resources" : studio.page;
  useEffect(() => {
    if (!sessionsOpen) return;
    function dismiss(event: PointerEvent) {
      if (event.target instanceof Element && !event.target.closest(".sidebar-sessions, .sidebar-nav-section--conversation")) {
        setSessionsOpen(false);
      }
    }
    function escape(event: KeyboardEvent) {
      if (event.key === "Escape") setSessionsOpen(false);
    }
    document.addEventListener("pointerdown", dismiss);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", dismiss);
      document.removeEventListener("keydown", escape);
    };
  }, [sessionsOpen]);
  const [collapsed, setCollapsed] = useState(
    () => localStorage.getItem("vilox.sidebar.collapsed") === "true",
  );
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [createMode, setCreateMode] = useState<WorkspaceCreateMode>("managed");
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
    studio.setError("");
    setName("");
    setCreateMode("managed");
    setRoot("");
    setCreating(true);
  }

  const engineTone = studio.connection === "connecting" ? "warn" : studio.online ? "ok" : "err";
  const engineLabel = studio.connection === "connecting" ? "连接中" : studio.online ? "已连接" : "未连接";
  const unknownWorkspace = studio.online
    && Boolean(studio.route.workspaceId)
    && !studio.workspaces.some(item => item.workspaceId === studio.route.workspaceId);

  function content() {
    if (studio.online && studio.workspaces.length === 0 && studio.page === "overview") {
      return (
        <EmptyState
          icon={<FolderSearch size={32} />}
          title="创建第一个工作区"
          description="选择已有项目目录，或让 Vilox 创建一个新目录。"
          action={<Button variant="primary" onClick={openCreate}>新建工作区</Button>}
        />
      );
    }
    if (unknownWorkspace) {
      return (
        <EmptyState
          icon={<FolderSearch size={32} strokeWidth={1.75} />}
          title="链接里的工作区不存在"
          description={studio.workspaces.length
            ? "请从左上角工作区菜单选择一个已有工作区，或新建工作区。"
            : "当前没有可选择的工作区，请新建工作区。"}
          action={studio.workspaces.length
            ? <Button variant="primary" onClick={() => studio.navigate("overview", { workspaceId: "" })}>返回首页</Button>
            : <Button variant="primary" onClick={openCreate}>新建工作区</Button>}
        />
      );
    }
    switch (studio.page) {
      case "devices": return <Devices initialDeviceId={studio.route.deviceId} />;
      case "cases": return <Cases />;
      case "runs": return <Runs />;
      case "network": return <Network />;
      case "extensions": return <Extensions />;
      case "settings": return <Settings tab={studio.route.settingsTab} />;
      default: return <Home controller={homeSessions} onCreateWorkspace={openCreate} />;
    }
  }

  return (
    <div className="app">
      <Sidebar
        items={[
          ...PRIMARY_PAGES.map(page => page.id === "extensions"
            ? { ...page, label: "插件", icon: Puzzle }
            : page),
          { id: "resources", label: "资源", icon: PackageOpen, group: "capability" },
          ...pinnedPages.map(item => ({ ...item, icon: PanelsTopLeft, group: "capability" as const })),
          { id: "sessions", label: "会话", icon: MessageSquare, group: "conversation" },
        ]}
        footerItems={[...SECONDARY_PAGES]}
        active={sessionsOpen ? "sessions" : activePage}
        onNavigate={id => {
          if (id === "sessions") setSessionsOpen(value => !value);
          else if (id === "resources") studio.navigate("extensions", { extensionTab: "resources" });
          else if (id === "extensions") studio.navigate("extensions", { extensionTab: "plugins" });
          else if (pinnedPages.some(item => item.id === id)) studio.navigate("extensions", { pluginPage: id });
          else studio.navigate(id as Page);
        }}
        header={<WorkspaceMenu onCreate={openCreate} />}
        sessions={
          <SidebarSessions
            controller={homeSessions}
            floating={sessionsOpen}
            onSelect={() => setSessionsOpen(false)}
          />
        }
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
              {studio.error && !creating && (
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
        <AskVilox controller={homeSessions} />
      </section>
      <Dialog
        open={creating}
        title="新建工作区"
        onClose={() => { studio.setError(""); setCreating(false); }}
        footer={
          <>
            <Button variant="secondary" onClick={() => { studio.setError(""); setCreating(false); }}>取消</Button>
            <Button
              variant="primary"
              type="submit"
              form="workspace-create"
              disabledReason={!studio.online
                ? "引擎未连接"
                : studio.busy
                  ? "正在创建工作区"
                  : createMode === "managed" && !name.trim()
                    ? "请填写名称"
                    : createMode !== "managed" && !root.trim()
                      ? createMode === "example" ? "请填写解压目录" : "请选择目录"
                      : undefined}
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
            const workspaceName = name.trim();
            if (studio.busy) return;
            if (createMode === "managed") {
              if (!workspaceName) return;
              void studio.createWorkspace({ name: workspaceName }).then(value => {
                if (!value) return;
                setCreating(false);
                studio.navigate("settings", { settingsTab: "workspace", workspaceId: value.workspaceId });
              });
              return;
            }
            const trimmedRoot = root.trim();
            if (!trimmedRoot) return;
            if (createMode === "example") {
              void studio.createWorkspace({
                name: workspaceName || undefined,
                root: trimmedRoot,
                example: true,
              }).then(value => {
                if (!value) return;
                setCreating(false);
                studio.navigate("overview", { workspaceId: value.workspaceId });
              });
              return;
            }
            const fallbackName = lastPathSegment(root);
            void studio.createWorkspace({ name: workspaceName || fallbackName, root: trimmedRoot }).then(value => {
              if (!value) return;
              setCreating(false);
              studio.navigate("settings", { settingsTab: "workspace", workspaceId: value.workspaceId });
            });
          }}
        >
          <Field
            label="创建方式"
            hint={createMode === "managed"
              ? "由 Vilox 创建目录，移除工作区时可选择删除目录。"
              : createMode === "directory" ? "登记现有项目，文件保留在原目录。" : undefined}
          >
            <SegmentedControl
              ariaLabel="工作区位置"
              items={[
                { id: "managed", label: "托管工作区" },
                { id: "directory", label: "已有目录" },
                { id: "example", label: "Lab 示例" },
              ]}
              value={createMode}
              onChange={id => {
                studio.setError("");
                setCreateMode(id as WorkspaceCreateMode);
              }}
            />
          </Field>
          {createMode === "example" && (
            <div className="ui-field">
              <span className="ui-field-hint">
                按模拟器平台
                <a
                  href={LAB_EXAMPLE_RELEASE_URL}
                  target="_blank"
                  rel="noreferrer"
                >下载 Lab 示例</a>，解压后粘贴含有 example.json 的目录路径。
              </span>
            </div>
          )}
          <Field
            label="名称"
            hint={createMode === "example"
              ? "可选，显示在侧栏的工作区切换里。"
              : "显示在侧栏的工作区切换里。"}
          >
            <Input
              value={name}
              onChange={event => setName(event.target.value)}
              placeholder={createMode === "example"
                ? "可选，例如：Lab 示例"
                : createMode === "directory" ? lastPathSegment(root) || "例如：我的项目" : "例如：我的项目"}
              autoFocus
            />
          </Field>
          {createMode !== "managed" && (
            <div className="ui-field settings-path-field">
              <label className="ui-field-label" htmlFor="workspace-root">
                {createMode === "example" ? "解压目录" : "目录"}
              </label>
              <span className="settings-path-row">
                <Input
                  id="workspace-root"
                  value={root}
                  onChange={event => setRoot(event.target.value)}
                  placeholder={createMode === "example" ? "/Users/you/Downloads/vilox-lab" : "/Users/you/project"}
                />
              </span>
              {createMode === "directory" && (
                <span className="ui-field-hint">用例、Mock 和运行记录都保存在这个目录。</span>
              )}
            </div>
          )}
          {studio.error && (
            <p role="alert" className="case-error-text">{studio.error}</p>
          )}
        </form>
      </Dialog>
      <Toaster />
    </div>
  );
}

export function App() {
  return (
    <StudioProvider>
      <PluginUIProvider><WorkspaceShell /></PluginUIProvider>
    </StudioProvider>
  );
}
