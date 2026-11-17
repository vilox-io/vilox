import { useEffect, useState, type ReactNode } from "react";
import { call } from "../bridge";
import { EngineSettings } from "./EngineSettings";
import { ModelSettings } from "./ModelSettings";
import { WorkspaceManagement } from "./WorkspaceManagement";
import { APP_PLATFORMS, workspaceApps, workspaceAllowedApps } from "../workspace-apps";
import type { Perform } from "../types";
import type { Workspace } from "../generated/protocol";
import { json } from "../components/ui";
import { SETTINGS_TABS, type SettingsTab } from "../navigation";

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
  const tab = settingsTab && (workspace || settingsTab === "engine") ? settingsTab : workspace ? "project" : "engine";
  const [policy, setPolicy] = useState("{}");
  const [evidence, setEvidence] = useState("{}");
  const project = current?.workspaceId === workspace ? current : undefined;
  // Native form defaults belong to this exact Engine configuration. A new
  // workspace or updated configuration must not retain the old DOM values.
  const projectFormKey = JSON.stringify([workspace, project?.name, project?.apps, project?.allowedApps, project?.backendOrigins]);
  useEffect(() => {
    setPolicy(project ? json(project.policy) : "{}");
    setEvidence(project ? json(project.evidence) : "{}");
  }, [project]);
  return (
    <div className="settings-layout">
      <nav className="panel" aria-label="设置分类">
        {Object.entries(SETTINGS_TABS).map(([id, label]) => (
          <button
            className={id === tab ? "selected" : ""}
            key={id}
            disabled={!workspace && id !== "engine"}
            onClick={() => { window.location.hash = "#/settings?tab=" + id; }}
          >
            {label}
          </button>
        ))}
      </nav>
      <section className="panel settings-content">
        <h2>{SETTINGS_TABS[tab]}</h2>
        <p className="muted" role="note">
          {tab === "engine"
            ? "本机共享：这台 Mac 上所有项目共用同一个执行引擎。"
            : <>当前项目：<strong>{project?.name || workspace}</strong>。本页设置按当前项目单独保存。</>}
        </p>
        {tab === "engine" && <EngineSettings online={online} />}
        {tab === "project" && !project && <p className="muted">尚未读取到当前项目设置。</p>}
        {tab === "project" && project && (
          <form
            key={projectFormKey}
            onSubmit={(e) => {
              e.preventDefault();
              if (!online) return;
              const f = new FormData(e.currentTarget);
              void perform(
                () =>
                  call("workspace.update", project.workspaceId, {
                    name: String(f.get("name") ?? ""),
                    apps: workspaceApps(f, project.apps),
                    allowedApps: workspaceAllowedApps(f, project.allowedApps),
                    backendOrigins: String(f.get("backend") ?? "")
                      .split("\n")
                      .filter(Boolean),
                  }),
                "项目设置已保存。",
              );
            }}
          >
            <label>
              工作区名称
              <input name="name" defaultValue={project.name} required />
            </label>
            <p className="muted">建议按项目或用途命名，便于长期复用。</p>
            <p className="muted">主 App 是本平台的默认目标；额外 App 只加入该平台的项目交互范围，无需重复填写主 App。</p>
            {APP_PLATFORMS.map((p) => (
              <div key={p}>
                <label>
                  {p} 主 App 身份
                  <input name={p} defaultValue={project.apps[p] ?? ""} />
                </label>
                <label>
                  {p} 额外允许交互的 App（每行一个）
                  <textarea name={`${p}AllowedApps`} defaultValue={project.allowedApps?.[p]?.join("\n") ?? ""} />
                </label>
              </div>
            ))}
            <p className="muted">保存项目范围不会自动扩展已准备设备的权限。新增 App 须在设备准备范围覆盖后才能交互。</p>
            <label>
              允许的测试后端源地址（每行一个）
              <textarea
                name="backend"
                defaultValue={project.backendOrigins?.join("\n") ?? ""}
              />
            </label>
            <p className="muted">
              后端请求仅使用当前项目明确允许的测试源地址。
            </p>
            <button className="primary" disabled={!online}>
              保存项目
            </button>
          </form>
        )}
        {tab === "project" && <WorkspaceManagement current={project} online={online} perform={perform} />}
        {tab === "models" && <ModelSettings workspace={workspace} online={online} perform={perform} />}
        {tab === "permissions" && !project && <p className="muted">尚未读取到当前项目设置。</p>}
        {tab === "permissions" && project && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void perform(
                () =>
                  call("policy.update", project.workspaceId, {
                    policy: JSON.parse(policy),
                    evidence: JSON.parse(evidence),
                  }),
                "项目权限与存储策略已保存。",
              );
            }}
          >
            <label>
              项目权限策略
              <textarea
                className="code-editor"
                value={policy}
                onChange={(e) => setPolicy(e.target.value)}
              />
            </label>
            <label>
              证据保留期与容量
              <textarea
                className="code-editor"
                value={evidence}
                onChange={(e) => setEvidence(e.target.value)}
              />
            </label>
            <p className="muted">
              MCP 的设备控制、网络调试、测试运行和版本接受分别使用
              mcp.device、mcp.network、mcp.run、mcp.freeze，默认关闭。
              本地程序使用独立的 program.device、program.network、program.run，默认只读。
              人工核对不提供解除输入隔离的策略开关。
            </p>
            <button className="primary" disabled={!online}>
              保存项目策略
            </button>
          </form>
        )}

        {tab === "permissions" && children}
      </section>
    </div>
  );
}
