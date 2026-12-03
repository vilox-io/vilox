import { useEffect, useState, type ReactNode } from "react";
import { Cpu, FolderKanban, ShieldCheck, Sparkles } from "lucide-react";
import { call } from "../bridge";
import { EngineSettings } from "./EngineSettings";
import { ModelSettings } from "./ModelSettings";
import { WorkspaceManagement } from "./WorkspaceManagement";
import { WorkspaceFiles } from "./WorkspaceFiles";
import {
  APP_PLATFORMS,
  workspaceApps,
  workspaceAllowedApps,
} from "../workspace-apps";
import type { Perform } from "../types";
import type { Workspace } from "../generated/protocol";
import { json } from "../components/ui";
import { SETTINGS_TABS, type SettingsTab } from "../navigation";
import { Button, EmptyState, Field, PageHeader, toast } from "../ui";
import "../styles/settings.css";
import { ProtocolSources } from "./settings/ProtocolSources";
import { NetworkSettings } from "./settings/NetworkSettings";
import { MockMigration } from "./settings/MockMigration";
import "./settings/settings-extra.css";

const TAB_ICONS = {
  engine: Cpu,
  project: FolderKanban,
  models: Sparkles,
  permissions: ShieldCheck,
} satisfies Record<SettingsTab, typeof Cpu>;

export function Settings({
  workspace,
  settingsTab,
  current,
  online,
  perform,
  children,
}: {
  workspace: string;
  settingsTab?: SettingsTab;
  current?: Workspace;
  online: boolean;
  perform: Perform;
  children?: ReactNode;
}) {
  const tab: SettingsTab =
    settingsTab && (workspace || settingsTab === "engine")
      ? settingsTab
      : workspace
        ? "project"
        : "engine";
  const [policy, setPolicy] = useState("{}");
  const [evidence, setEvidence] = useState("{}");
  const project = current?.workspaceId === workspace ? current : undefined;
  const captureHosts = project?.captureHosts ?? [];
  // Native form defaults belong to this exact Engine configuration. A new
  // workspace or updated configuration must not retain the old DOM values.
  const projectFormKey = JSON.stringify([
    workspace,
    project?.name,
    project?.apps,
    project?.allowedApps,
    project?.backendOrigins,
  ]);
  useEffect(() => {
    setPolicy(project ? json(project.policy) : "{}");
    setEvidence(project ? json(project.evidence) : "{}");
  }, [project]);
  return (
    <div className="settings-page">
      <PageHeader
        title="设置"
        description="管理本机引擎与当前项目的运行配置。"
      />
      <div className="settings-layout">
        <nav className="settings-nav" aria-label="设置分类">
          {(Object.keys(SETTINGS_TABS) as SettingsTab[]).map((id) => {
            const Icon = TAB_ICONS[id];
            return (
              <button
                className={
                  "settings-nav-item" + (id === tab ? " is-selected" : "")
                }
                key={id}
                type="button"
                aria-current={id === tab ? "page" : undefined}
                disabled={!workspace && id !== "engine"}
                onClick={() => {
                  window.location.hash = "#/settings?tab=" + id;
                }}
              >
                <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
                <span>{SETTINGS_TABS[id]}</span>
              </button>
            );
          })}
        </nav>
        <section className="settings-pane" aria-labelledby={"settings-" + tab}>
          <header className="settings-pane-head">
            <div>
              <h2 id={"settings-" + tab}>{SETTINGS_TABS[tab]}</h2>
              <p>
                {tab === "engine"
                  ? "这台 Mac 上的项目共用同一个执行引擎。"
                  : project
                    ? project.name
                    : workspace
                      ? "当前项目设置尚未读取。"
                      : "选择一个项目后可编辑项目配置。"}
              </p>
            </div>
          </header>
          {tab === "engine" && <EngineSettings online={online} />}
          {tab === "project" && !project && (
            <EmptyState
              icon={<FolderKanban size={32} strokeWidth={1.75} />}
              title="尚未读取项目"
              description="选择项目后，在此编辑 App 范围与项目文件。"
            />
          )}
          {tab === "project" && project && (
            <>
              <form
                id="project-settings"
                className="settings-form"
                key={projectFormKey}
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!online) return;
                  const f = new FormData(e.currentTarget);
                  void perform(() =>
                    call("workspace.update", project.workspaceId, {
                      name: String(f.get("name") ?? ""),
                      apps: workspaceApps(f, project.apps),
                      allowedApps: workspaceAllowedApps(f, project.allowedApps),
                      backendOrigins: String(f.get("backend") ?? "")
                        .split("\n")
                        .filter(Boolean),
                    }),
                  ).then((saved) => {
                    if (saved) toast("项目设置已保存", "ok");
                  });
                }}
              >
                <section className="settings-section">
                  <h3>项目</h3>
                  <Field label="项目名称" hint="用于项目列表、运行记录与报告。">
                    <input name="name" defaultValue={project.name} required />
                  </Field>
                </section>
                <section className="settings-section">
                  <h3>App 范围</h3>
                  {APP_PLATFORMS.map((p) => (
                    <div className="settings-platform" key={p}>
                      <h4>{p}</h4>
                      <Field label="主 App" hint={`${p} 的默认目标。`}>
                        <input name={p} defaultValue={project.apps[p] ?? ""} />
                      </Field>
                      <Field label="额外 App" hint="每行一个 App 身份。">
                        <textarea
                          name={`${p}AllowedApps`}
                          defaultValue={
                            project.allowedApps?.[p]?.join("\n") ?? ""
                          }
                        />
                      </Field>
                    </div>
                  ))}
                  <p className="settings-note">
                    新增 App 还须包含在设备准备范围中。
                  </p>
                </section>
                <section className="settings-section">
                  <h3>测试后端</h3>
                  <Field
                    label="允许的源地址"
                    hint="每行一个；后端请求只使用这些地址。"
                  >
                    <textarea
                      name="backend"
                      defaultValue={project.backendOrigins?.join("\n") ?? ""}
                    />
                  </Field>
                </section>
              </form>
              <div className="settings-savebar">
                <Button
                  variant="primary"
                  type="submit"
                  form="project-settings"
                  disabledReason={!online ? "引擎未连接" : undefined}
                >
                  保存
                </Button>
              </div>
              <ProtocolSources online={online} />
              <NetworkSettings
                workspace={workspace}
                online={online}
                captureHosts={captureHosts}
              />
              <MockMigration workspace={workspace} online={online} />
              <WorkspaceFiles workspace={workspace} online={online} />
              <WorkspaceManagement
                current={project}
                online={online}
                perform={perform}
              />
            </>
          )}
          {tab === "models" && (
            <ModelSettings
              workspace={workspace}
              online={online}
              perform={perform}
            />
          )}
          {tab === "permissions" && !project && (
            <EmptyState
              icon={<ShieldCheck size={32} strokeWidth={1.75} />}
              title="尚未读取项目"
              description="选择项目后可配置权限与证据存储。"
            />
          )}
          {tab === "permissions" && project && (
            <>
              <form
                id="permission-settings"
                className="settings-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  void perform(() =>
                    call("policy.update", project.workspaceId, {
                      policy: JSON.parse(policy),
                      evidence: JSON.parse(evidence),
                    }),
                  ).then((saved) => {
                    if (saved) toast("项目权限与存储策略已保存", "ok");
                  });
                }}
              >
                <section className="settings-section">
                  <h3>访问策略</h3>
                  <Field
                    label="策略 JSON"
                    hint="设备、抓包、运行与版本权限默认关闭。"
                  >
                    <textarea
                      className="code-editor"
                      value={policy}
                      onChange={(e) => setPolicy(e.target.value)}
                    />
                  </Field>
                  <p className="settings-note">
                    MCP：mcp.device、mcp.network、mcp.run、mcp.freeze。本地程序默认只读。
                  </p>
                </section>
                <section className="settings-section">
                  <h3>证据存储</h3>
                  <Field
                    label="保留与容量 JSON"
                    hint="按项目保存证据保留期与容量。"
                  >
                    <textarea
                      className="code-editor"
                      value={evidence}
                      onChange={(e) => setEvidence(e.target.value)}
                    />
                  </Field>
                </section>
              </form>
              <div className="settings-savebar">
                <Button
                  variant="primary"
                  type="submit"
                  form="permission-settings"
                  disabledReason={!online ? "引擎未连接" : undefined}
                >
                  保存
                </Button>
              </div>
              {children && (
                <section className="settings-section">{children}</section>
              )}
            </>
          )}
        </section>
      </div>
    </div>
  );
}
