import { useEffect, useState } from "react";
import { call } from "../bridge";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
  date,
  json,
  names,
} from "../components/ui";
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
  const [tab, setTab] = useState("项目");
  const [policy, setPolicy] = useState("{}");
  const [privacy, setPrivacy] = useState("{}");
  useEffect(() => {
    if (current) {
      setPolicy(json(current.policy));
      setPrivacy(json(current.privacy));
    }
  }, [current]);
  return (
    <div className="settings-layout">
      <nav className="panel" aria-label="设置分类">
        {["项目", "模型", "隐私与权限"].map((t) => (
          <button
            className={t === tab ? "selected" : ""}
            key={t}
            onClick={() => setTab(t)}
          >
            {t}
          </button>
        ))}
      </nav>
      <section className="panel settings-content">
        <h2>{tab}</h2>
        {tab === "项目" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              const apps: Record<string, string> = {};
              for (const p of ["android", "ios", "harmony", "fake"]) {
                const v = String(f.get(p) ?? "");
                if (v) apps[p] = v;
              }
              void perform(
                () =>
                  call("workspace.update", workspace, {
                    name: f.get("name"),
                    apps,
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
            {["android", "ios", "harmony", "fake"].map((p) => (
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
              密钥只保存 Keychain 引用。用 vilox secret set
              录入本机密钥，再在项目策略声明允许的引用与后端字段。
            </p>
            <button className="primary" disabled={!online}>
              保存项目
            </button>
          </form>
        )}
        {tab === "模型" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const f = new FormData(e.currentTarget);
              void perform(
                () =>
                  call("model.configure", workspace, {
                    role: f.get("role"),
                    provider: f.get("provider"),
                    endpoint: f.get("endpoint"),
                    model: f.get("model"),
                    credentialRef: f.get("credential"),
                    budget: {
                      maxSteps: Number(f.get("steps")),
                      maxTokens: Number(f.get("tokens")),
                      maxWallMs: Number(f.get("wall")) * 1000,
                      maxOutputTokens: 1024,
                    },
                  }),
                "模型角色配置已保存。",
              );
            }}
          >
            <p>规划、只读复核与诊断分别配置。模型输出不直接决定测试通过。</p>
            <label>
              角色
              <select name="role">
                <option value="planner">探索规划</option>
                <option value="reviewer">只读复核</option>
                <option value="diagnostic">诊断</option>
              </select>
            </label>
            <label>
              接口
              <select name="provider">
                <option value="openai">OpenAI 兼容</option>
                <option value="anthropic">Anthropic</option>
                <option value="local">仅本地端点</option>
              </select>
            </label>
            <label>
              完整请求端点
              <input
                type="url"
                name="endpoint"
                required
                placeholder="https://…/v1/chat/completions"
              />
            </label>
            <label>
              模型标识
              <input name="model" required />
            </label>
            <label>
              Keychain 凭据引用
              <input name="credential" placeholder="keychain:vilox/model-key" />
            </label>
            <div className="form-grid">
              <label>
                最多调用
                <input
                  type="number"
                  name="steps"
                  defaultValue={30}
                  min={1}
                  max={200}
                />
              </label>
              <label>
                保守 token 预算
                <input
                  type="number"
                  name="tokens"
                  defaultValue={100000}
                  min={100}
                />
              </label>
              <label>
                时间预算（秒）
                <input type="number" name="wall" defaultValue={180} min={1} />
              </label>
            </div>
            <p className="muted">
              只保存结构化输出与简短公开说明，不保存私有思考或完整配置日志。
            </p>
            <button className="primary" disabled={!online}>
              保存此角色
            </button>
          </form>
        )}
        {tab === "隐私与权限" && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void perform(
                () =>
                  call("policy.update", workspace, {
                    policy: JSON.parse(policy),
                    privacy: JSON.parse(privacy),
                  }),
                "项目隐私与权限策略已保存。",
              );
            }}
          >
            <div className="notice">
              已知秘密会精确替换；截图按已知敏感对象遮罩。不保证清除未知个人信息。
            </div>
            <label>
              权限与模型外发策略
              <textarea
                className="code-editor"
                value={policy}
                onChange={(e) => setPolicy(e.target.value)}
              />
            </label>
            <label>
              保留期、容量与敏感选择器
              <textarea
                className="code-editor"
                value={privacy}
                onChange={(e) => setPrivacy(e.target.value)}
              />
            </label>
            <p className="muted">
              MCP
              的运行权限默认关闭；人工核对不提供解除输入隔离的策略开关。原始证据首版不进入离线缓存。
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