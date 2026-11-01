import { useEffect, useState } from "react";
import { call } from "../bridge";
import { EngineSettings } from "./EngineSettings";
import { ModelSettings } from "./ModelSettings";
import { APP_PLATFORMS, workspaceApps } from "../workspace-apps";
import type { Perform } from "../types";
import type { Workspace } from "../generated/protocol";
import { json } from "../components/ui";

export function Settings({
  workspace,
  current,
  online,
  perform,
}: {
  workspace: string;
  current?: Workspace;
  online: boolean;
  perform: Perform;
}) {
  const [tab, setTab] = useState(workspace ? "项目" : "引擎");
  const [policy, setPolicy] = useState("{}");
  const [evidence, setEvidence] = useState("{}");
  useEffect(() => {
    if (current) {
      setPolicy(json(current.policy));
      setEvidence(json(current.evidence));
    }
  }, [current]);
  return (
    <div className="settings-layout">
      <nav className="panel" aria-label="设置分类">
        {["引擎", "项目", "模型", "权限与存储"].map((t) => (
          <button
            className={t === tab ? "selected" : ""}
            key={t}
            disabled={!workspace && t !== "引擎"}
            onClick={() => setTab(t)}
          >
            {t}
          </button>
        ))}
      </nav>
      <section className="panel settings-content">
        <h2>{tab}</h2>
        {tab === "引擎" && <EngineSettings online={online} />}
        {tab === "项目" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              void perform(
                () =>
                  call("workspace.update", workspace, {
                    name: String(f.get("name") ?? ""),
                    apps: workspaceApps(f),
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
              <input name="name" defaultValue={current?.name} required />
            </label>
            {APP_PLATFORMS.map((p) => (
              <label key={p}>
                {p} App 身份
                <input name={p} defaultValue={current?.apps[p] ?? ""} />
              </label>
            ))}
            <label>
              允许的测试后端源地址（每行一个）
              <textarea
                name="backend"
                defaultValue={current?.backendOrigins?.join("\n") ?? ""}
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
        {tab === "模型" && <ModelSettings workspace={workspace} online={online} perform={perform} />}
        {tab === "权限与存储" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void perform(
                () =>
                  call("policy.update", workspace, {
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

      </section>
    </div>
  );
}
