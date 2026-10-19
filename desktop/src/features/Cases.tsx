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
const initialFlow =
  'case: 登录后首页\nrequires:\n  首页姓名: ui\nsteps:\n  - launch\n  - check:\n      id: 首页姓名\n      ui: {id: greeting, text: {equals: "你好，林同学"}}\n';
export function CaseEditor({
  workspace,
  devices,
  drafts,
  versions,
  online,
  perform,
}: {
  workspace: string;
  devices: Device[];
  drafts: Draft[];
  versions: CaseVersion[];
  online: boolean;
  perform: Perform;
}) {
  const [id, setId] = useState("");
  const [title, setTitle] = useState("登录后首页");
  const [source, setSource] = useState(initialFlow);
  const [kind, setKind] = useState<"flow" | "typescript">("flow");
  const [tab, setTab] = useState("flow");
  const [collection, setCollection] = useState("");
  const [entries, setEntries] = useState("");
  const [matrix, setMatrix] = useState<
    Array<{ testId: string; title: string; row?: Record<string, string> }>
  >([]);
  const [trial, setTrial] = useState(false);
  return (
    <div className="editor-layout">
      <section className="panel case-list">
        <h2>用例</h2>
        <button
          className="subtle"
          disabled={!online}
          onClick={() => {
            setId("");
            setTitle("新用例");
            setSource(initialFlow);
            setKind("flow");
            setTab("flow");
            setEntries("");
            setCollection("");
            setMatrix([]);
          }}
        >
          ＋ 新草稿
        </button>
        {drafts.map((d) => (
          <button
            className={id === d.caseId ? "selected" : ""}
            key={d.caseId}
            onClick={() => {
              setId(d.caseId);
              setTitle(d.title);
              setSource(d.source);
              setEntries(d.sourceKind === "typescript" ? d.source : "");
              setKind(d.sourceKind);
              setTab(d.sourceKind === "flow" ? "flow" : "code");
              setCollection("");
              setMatrix([]);
            }}
          >
            {d.title}
            <small>草稿</small>
          </button>
        ))}
        <h3>已冻结版本</h3>
        {versions.map((v) => (
          <div className="version-row" key={v.caseId + v.version}>
            {v.title}
            <span>v{v.version}</span>
          </div>
        ))}
      </section>
      <section className="panel editor">
        <div className="editor-header">
          <input
            aria-label="用例标题"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            disabled={!online}
          />
          <span className="draft-label">草稿</span>
        </div>
        <div className="tabs">
          <button aria-selected={tab === "flow"} onClick={() => setTab("flow")}>
            Flow
          </button>
          <button aria-selected={tab === "code"} onClick={() => setTab("code")}>
            代码
          </button>
        </div>
        {tab === "flow" ? (
          <textarea
            className="code-editor"
            aria-label="Flow 源码"
            spellCheck={false}
            value={source}
            onChange={(e) => {
              setSource(e.target.value);
              setKind("flow");
              setCollection("");
              setMatrix([]);
            }}
            disabled={!online}
          />
        ) : (
          <>
            <p className="muted">
              TS 作者文件保存在你的项目中。收集会冻结模块图、数据与
              runtime；任意 TS 不承诺反向转为 Flow。
            </p>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const entries = String(
                  new FormData(e.currentTarget).get("entries"),
                )
                  .split("\n")
                  .map((s) => s.trim())
                  .filter(Boolean);
                void perform(async () => {
                  const def = await call<{
                    definitionHash: string;
                    manifest: Array<{
                      testId: string;
                      title: string;
                      row?: Record<string, string>;
                    }>;
                  }>("case.collect", workspace, {
                    entryPoints: entries,
                    config: {},
                  });
                  setCollection(def.definitionHash);
                  setMatrix(def.manifest);
                  setKind("typescript");
                }, "源码与数据快照已收集；尚未冻结。");
              }}
            >
              <label>
                作者文件（相对项目路径，每行一个）
                <textarea
                  name="entries"
                  placeholder="tests/home.vilox.ts"
                  value={entries}
                  onChange={(event) => {
                    setEntries(event.target.value);
                    setCollection("");
                    setMatrix([]);
                  }}
                  required
                />
              </label>
              <button disabled={!online}>收集 TypeScript 用例</button>
            </form>
            {collection && <code className="hash">{collection}</code>}
            {matrix.length > 0 && (
              <div className="matrix-preview">
                <h3>收集矩阵 · {matrix.length} 个用例/数据行 × 所选设备</h3>
                <table>
                  <thead>
                    <tr>
                      <th>用例</th>
                      <th>冻结的数据行</th>
                    </tr>
                  </thead>
                  <tbody>
                    {matrix.map((test) => (
                      <tr key={test.testId}>
                        <td>{test.title}</td>
                        <td>
                          <code>{JSON.stringify(test.row ?? {})}</code>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
        <div className="editor-footer">
          <button
            disabled={!online || kind !== "flow" || !id}
            onClick={() => setTrial(true)}
          >
            在设备上试跑草稿
          </button>
          <button
            disabled={!online || kind !== "flow"}
            onClick={() =>
              void perform(async () => {
                const d = await call<Draft>("case.save", workspace, {
                  caseId: id,
                  title,
                  source,
                  sourceKind: kind,
                });
                setId(d.caseId);
              }, "草稿已保存。")
            }
          >
            保存草稿
          </button>
          {kind === "flow" && id && (
            <button
              disabled={!online}
              onClick={() =>
                void perform(async () => {
                  const exported = await call<{ source: string }>(
                    "case.exportTS",
                    workspace,
                    { caseId: id },
                  );
                  await navigator.clipboard.writeText(exported.source);
                }, "单向 TS 导出已复制。")
              }
            >
              导出 TS
            </button>
          )}
          <button
            className="primary"
            disabled={!online || (!id && !collection)}
            onClick={() =>
              void perform(async () => {
                const saved = await call<Draft>("case.save", workspace, {
                  caseId: id,
                  title,
                  source: kind === "flow" ? source : entries,
                  sourceKind: kind,
                });
                setId(saved.caseId);
                await call("case.freeze", workspace, {
                  caseId: saved.caseId,
                  ...(kind === "typescript"
                    ? { collectionId: collection }
                    : {}),
                });
              }, "已冻结新版本；历史结果不会改变。")
            }
          >
            冻结为新版本
          </button>
        </div>
      </section>
      {trial && (
        <Modal title="草稿试验 · 临时不可变快照" close={() => setTrial(false)}>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const form = new FormData(event.currentTarget);
              void perform(async () => {
                await call("case.save", workspace, {
                  caseId: id,
                  title,
                  source,
                  sourceKind: "flow",
                });
                await call("case.tryDraft", workspace, {
                  caseId: id,
                  deviceIds: form.getAll("devices"),
                });
                setTrial(false);
              }, "已提交草稿试验；不会变成正式冻结回归。");
            }}
          >
            <DeviceChoices devices={devices} />
            <p className="muted">
              仍走同一输入准入、日志、网络冲突和证据管线。
            </p>
            <button className="primary" disabled={!online}>
              试跑所选设备
            </button>
          </form>
        </Modal>
      )}
      <aside className="panel inspector">
        <h2>检查项与准入</h2>
        <details>
          <summary>从需求生成草稿</summary>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const goal = new FormData(event.currentTarget).get("goal");
              void perform(async () => {
                const draft = await call<Draft>("case.planDraft", workspace, {
                  goal,
                });
                setId(draft.caseId);
                setTitle(draft.title);
                setSource(draft.source);
                setKind("flow");
                setTab("flow");
                setCollection("");
              }, "模型只生成草稿；请复核步骤与检查项后再冻结。");
            }}
          >
            <label>
              测试目标
              <textarea name="goal" required />
            </label>
            <button disabled={!online}>生成待复核草稿</button>
          </form>
        </details>
        <details>
          <summary>直接提交智能验证</summary>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const form = new FormData(event.currentTarget);
              const goal = String(form.get("verificationGoal") ?? "").trim();
              const deviceIds = form.getAll("devices").map(String);
              void perform(
                () => call("verification.submit", workspace, { goal, deviceIds, execute: true }),
                "验证任务已提交；引擎会生成快照、执行并封存报告。",
              );
            }}
          >
            <label>
              需求与预期
              <textarea name="verificationGoal" required placeholder="例如：搜索空列表时显示空态，并确认请求命中给定 Mock。" />
            </label>
            <DeviceChoices devices={devices} />
            <p className="muted">这里直接进入同一验证入口；模型只负责提出草稿，业务通过仍由 UI、网络、后端和视觉检查项决定。</p>
            <button className="primary" disabled={!online}>提交并验证</button>
          </form>
        </details>
        <p>
          检查项在 <code>requires</code> 中声明来源，冻结后不可修改。
        </p>
        <ul className="plain-list">
          <li>✓ UI / 网络 / 视觉 / 后端分别保留证据</li>
          <li>◐ 纯值与模型复核不能独立形成业务通过</li>
          <li>○ 录制、探索只生成草稿</li>
          <li>! 重试需要输入已结算、清理闭合和 reset 回执</li>
        </ul>
        <p className="muted">
          零检查项的结果为“未决 · 未验证”。iOS 不支持 app-data
          reset，需要事先声明替代。
        </p>
      </aside>
    </div>
  );
}
