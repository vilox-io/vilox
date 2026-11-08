import { useEffect, useMemo, useRef, useState } from "react";
import { call, requestReference, StudioError, type StudioRequestReference } from "../bridge";
import { DeviceChoices, names } from "../components/ui";
import type { CaseDraftBase, Device, Run, MethodParams } from "../generated/protocol";
import type { Draft, Perform } from "../types";
import { appendPickedPaths, PathPicker } from "../native-picker";
import { CaseIterationDiff } from "./CaseIterationDiff";
import { parseEditorJSON } from "../editor-json";
import { GoalExecution } from "./GoalExecution";
import { TaskErrorActions, taskErrorMessage } from "./TaskErrorActions";

export type VerificationLocator = { verificationId: string } | { request: StudioRequestReference };
export type VerificationStatus = {
  verificationId: string;
  workspaceId?: string;
  state: string;
  error?: string;
  draft?: Draft;
  run?: Run;
};
type VerificationReport = { verificationId: string; reportAvailable: boolean; report?: { run: Run } };
export type VerificationView = {
  busy: boolean;
  locator?: VerificationLocator;
  status?: VerificationStatus;
  report?: VerificationReport;
  requestState?: string;
  error: string;
};
type Context = { workspace: string; online: boolean };
type Invoke = typeof call;
const verificationID = (value: unknown): value is string => typeof value === "string" && /^verification_[a-f0-9]{32}$/.test(value);

export function verificationLocator(value: unknown, workspace: string): VerificationLocator | undefined {
  if (!value || typeof value !== "object") return;
  const locator = value as Partial<{ verificationId: string; request: StudioRequestReference }>;
  if (verificationID(locator.verificationId)) return { verificationId: locator.verificationId };
  if (locator.request?.method === "verification.submit" && locator.request.workspaceId === workspace &&
      typeof locator.request.requestId === "string" && locator.request.requestId)
    return { request: { method: locator.request.method, workspaceId: locator.request.workspaceId, requestId: locator.request.requestId } };
}
function objectJSON(source: string, label: string): Record<string, unknown> | undefined {
  if (!source.trim()) return;
  const value = parseEditorJSON(source, `${label} 包含当前编辑器无法安全表示的数值，未提交；请保留字段原始类型。`);
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error(`${label} 必须是 JSON 对象。`);
  return value as Record<string, unknown>;
}
export function verificationParams(form: FormData, baseCase?: CaseDraftBase): MethodParams<"verification.submit"> {
  const goal = String(form.get("goal") ?? "").trim();
  const deviceIds = form.getAll("devices").map(String);
  const execute = form.get("execute") !== "draft";
  if (!goal) throw new Error("请填写测试目标。");
  if (execute && !deviceIds.length) throw new Error("请选择验证设备。");
  if (deviceIds.some((id) => !id) || new Set(deviceIds).size !== deviceIds.length) throw new Error("验证设备选择无效。");
  const expected = objectJSON(String(form.get("expected") ?? ""), "预期");
  const mock = objectJSON(String(form.get("mock") ?? ""), "Mock scopes");
  if (mock) for (const [scope, rules] of Object.entries(mock))
    if (!scope.trim() || !Array.isArray(rules) || !rules.length) throw new Error("每个 Mock scope 必须命名，并包含非空规则数组；{} 表示无给定 Mock。");
  const userPath = String(form.get("userPath") ?? "").trim();
  const lines = (key: string) => [...new Set(String(form.get(key) ?? "").split("\n").map((s) => s.trim()).filter(Boolean))];
  const documentRefs = lines("documentRefs");
  if (baseCase && (!baseCase.caseId || !Number.isSafeInteger(baseCase.revision) || baseCase.revision < 1)) throw new Error("续写需要当前用例的精确草稿版本。");
  const params = { goal, deviceIds, execute,
    ...(expected ? { expected } : {}), ...(mock ? { mock } : {}), ...(userPath ? { userPath } : {}),
    ...(documentRefs.length || baseCase && form.get("clearDocumentRefs") === "on" ? { documentRefs } : {}) };
  return baseCase ? { ...params, baseCase: { caseId: baseCase.caseId, revision: baseCase.revision } } : params;
}

// Engine owns task facts. This controller stores only their scoped locator and
// refreshes on the App's existing event/snapshot stream or an explicit readback.
export function createVerification(
  context: () => Context,
  notify: (value: VerificationView) => void,
  persist: (locator: VerificationLocator) => void,
  initial?: VerificationLocator,
  invoke: Invoke = call,
) {
  let revision = 0, refreshWanted = false, submissionError = "";
  let view: VerificationView = { busy: false, error: "", locator: initial };
  const update = (patch: Partial<VerificationView>) => { view = { ...view, ...patch }; notify(view); };
  const selected = () => JSON.stringify(context());
  function invalidate() { revision++; refreshWanted = false; view = { ...view, busy: false }; }
  function adopt(result: VerificationStatus) {
    if (!verificationID(result?.verificationId) || typeof result.state !== "string" ||
        (result.workspaceId !== undefined && result.workspaceId !== context().workspace) ||
        (result.run && (result.run.workspaceId !== context().workspace || typeof result.run.runId !== "string" || !result.run.runId)))
      throw new Error("验证响应缺少可核对的当前工作区任务身份。");
    const locator = { verificationId: result.verificationId };
    persist(locator);
    update({ locator, status: result, report: undefined, requestState: undefined });
    return result.draft;
  }

  async function refresh() {
    if (!context().online || !view.locator) return;
    if (view.busy) { refreshWanted = true; return; }
    const owner = { ...context() }, scope = selected(), request = revision;
    const current = () => request === revision && scope === selected() && context().online;
    update({ busy: true });
    try {
      if ("request" in view.locator!) {
        const reference = view.locator!.request;
        const record = await invoke("request.status", owner.workspace, {
          method: reference.method, requestId: reference.requestId,
        });
        if (!current()) return;
        update({ requestState: record.status });
        if (record.status !== "complete" || !record.result) {
          update({ error: "原请求尚无完整回执；不会自动重新提交。可在服务恢复后再次读回。" });
          return;
        }
        if (record.result.error?.code) {
          const error = record.result.error;
          const data = error.data as Partial<VerificationStatus> | undefined;
          if (!verificationID(data?.verificationId)) {
            update({ error: `${error.code}: ${error.message}；原请求已结束，未返回验证任务身份。` });
            return;
          }
          adopt(data as VerificationStatus);
          submissionError = `${error.code}: ${error.message}`;
          update({ error: submissionError });
        } else {
          adopt(record.result.result as VerificationStatus);
          update({ error: "" });
        }
      }
      if (!("verificationId" in view.locator!)) return;
      const id = view.locator!.verificationId;
      const status = await invoke("verification.status", owner.workspace, { verificationId: id });
      if (!current()) return;
      if (status.verificationId !== id || status.workspaceId !== owner.workspace || typeof status.state !== "string" ||
          (status.run && (status.run.workspaceId !== owner.workspace || typeof status.run.runId !== "string" || !status.run.runId)))
        throw new Error("验证状态与当前任务或工作区不匹配。");
      update({ status, report: undefined, error: submissionError });
      if (status.run?.sealedAt) {
        const report = await invoke("verification.report", owner.workspace, { verificationId: id });
        if (!current()) return;
        if (report.verificationId !== id || typeof report.reportAvailable !== "boolean" || (report.reportAvailable &&
            (report.report?.run.runId !== status.run.runId || report.report.run.workspaceId !== owner.workspace || !report.report.run.sealedAt)))
          throw new Error("验证报告与当前任务或运行不匹配。");
        update({ report });
      }
    } catch (error) {
      if (current()) update({ error: taskErrorMessage(error) });
    } finally {
      if (current()) {
        update({ busy: false });
        if (refreshWanted) { refreshWanted = false; void refresh(); }
      }
    }
  }
  async function submit(params: MethodParams<"verification.submit">): Promise<Draft | undefined> {
    if (!context().online || view.busy || (view.locator && "request" in view.locator && view.requestState !== "complete")) return;
    const owner = { ...context() }, scope = selected(), request = ++revision;
    const current = () => request === revision && scope === selected() && context().online;
    const reference = requestReference("verification.submit", owner.workspace);
    const locator = { request: reference };
    // Persist before dispatch so reloading a tab cannot silently lose an
    // in-flight submission or turn response loss into a second test run.
    persist(locator);
    submissionError = "";
    update({ locator, busy: true, status: undefined, report: undefined, requestState: undefined, error: "" });
    let draft: Draft | undefined;
    try {
      const result = await invoke("verification.submit", owner.workspace, params, reference.requestId);
      if (!current()) return;
      draft = adopt(result);
    } catch (error) {
      if (!current()) return;
      const data = error instanceof StudioError ? error.data as Partial<VerificationStatus> | undefined : undefined;
      if (verificationID(data?.verificationId)) { adopt(data as VerificationStatus); submissionError = taskErrorMessage(error); }
      update({ error: taskErrorMessage(error) });
    } finally {
      if (current()) {
        update({ busy: false });
        refreshWanted = false;
        await refresh();
      }
    }
    return current() ? draft : undefined;
  }
  return { submit, refresh, invalidate };
}

export function VerificationDetails({ view, online, loadDraft, openRun, openReport }: {
  view: VerificationView; online: boolean; loadDraft: (draft: Draft) => void;
  openRun: (run: Run) => void; openReport: (runId: string) => void;
}) {
  const status = view.status, run = status?.run;
  return <>
    {view.locator && <div className="notice notice-block" role="status">
      {"verificationId" in view.locator ? <>验证任务 <code>{view.locator.verificationId}</code></> : <>
        提交请求 <code>{view.locator.request.requestId}</code> · {view.requestState ?? "回执待确认"}
        <p>保持原请求身份，只读回状态，不会自动重新提交。</p>
      </>}
      {!online && <p>执行引擎连接尚未就绪；保留任务定位符，以下为上次读回状态。</p>}
      {status && <p>状态：{status.state === "review_required" ? "待审阅" : names[status.state] ?? status.state}{run?.sealedAt && run.verdict ? ` · ${names[run.verdict.headline] ?? run.verdict.headline}` : ""}</p>}
      {status?.state === "review_required" && <p>候选已保存；原有检查已改变或差异无法可靠计算，尚未自动执行。请查看差异，再明确试跑该版本。</p>}
      {status?.error && <><p className="warning-text">任务错误：{status.error}</p><TaskErrorActions error={status.error} /></>}
      {run && <p>运行 <code>{run.runId}</code> <button type="button" onClick={() => openRun(run)}>查看运行</button></p>}
      {view.report?.reportAvailable && run?.sealedAt ? <button type="button" onClick={() => openReport(run.runId)}>打开封存报告</button> :
        status && <p>尚无可读取的封存报告；草稿与执行状态不代表业务通过。</p>}
      {status?.draft && <>
        <p>以下是本验证任务生成时保存的 r{status.draft.revision} 快照；当前草稿可能已继续修改。</p>
        <CaseIterationDiff draft={status.draft} />
        <button type="button" disabled={!online} onClick={() => loadDraft(status.draft!)}>核对并载入生成草稿 r{status.draft.revision}</button>
      </>}
    </div>}
    {view.error && <><p className="warning-text" role="alert">{view.error}</p><TaskErrorActions error={view.error} /></>}
  </>;
}

export function Verification({ workspace, sessions, workspaceRoot = "", devices, online, asOf, mockSource, project = "", baseCase, clearBase, perform, loadDraft, openRun, openReport }: {
  workspace: string; sessions: import("../types").Session[]; devices: Device[]; online: boolean; asOf: string; mockSource: string; perform: Perform;
  workspaceRoot?: string;
  project?: string;
  baseCase?: CaseDraftBase; clearBase?: () => void;
  loadDraft: (draft: Draft) => void; openRun: (run: Run) => void; openReport: (runId: string) => void;
}) {
  const storageKey = "vilox:verification:" + workspace;
  const initial = useMemo(() => {
    try { return verificationLocator(JSON.parse(localStorage.getItem(storageKey) ?? "null"), workspace); } catch { return undefined; }
  }, [storageKey, workspace]);
  const [view, setView] = useState<VerificationView>({ busy: false, error: "", locator: initial });
  const [formError, setFormError] = useState("");
  const [submissionMode, setSubmissionMode] = useState("run");
  const [mock, setMock] = useState("");
  const [documentRefs, setDocumentRefs] = useState("");
  const context = useRef({ workspace, online });
  context.current = { workspace, online };
  const controller = useMemo(() => createVerification(() => context.current, setView,
    (locator) => localStorage.setItem(storageKey, JSON.stringify(locator)), initial), [initial, storageKey]);
  useEffect(() => { controller.invalidate(); return () => controller.invalidate(); }, [controller, online]);
  useEffect(() => { void controller.refresh(); }, [controller, online, asOf]);
  useEffect(() => { setMock(""); setFormError(""); setDocumentRefs(""); }, [baseCase?.caseId, baseCase?.revision]);
  return <><GoalExecution sessions={sessions} key={workspace} workspace={workspace} devices={devices} online={online} perform={perform} openRun={openRun} /><details open={!!view.locator || !!baseCase}>
    <summary>智能验证 · 需求、Mock 与操作路径</summary>
    {baseCase && <p className="notice" role="status">续写用例 <code>{baseCase.caseId}</code> · 草稿 revision {baseCase.revision}。
      规划期间原稿被修改将报冲突；旧冻结版本和运行结果不变。
      <button type="button" onClick={clearBase}>改为创建新用例</button></p>}
    {!online && <p role="status">执行引擎连接尚未就绪，提交不可用。<a href="#/settings?tab=engine">检查引擎设置</a>；保留原任务定位符，连接恢复后读回。</p>}
    {online && !devices.length && <p role="status">当前没有已发现的设备。<a href="#/devices">接入与准备设备</a>，或选择“只生成待复核草稿”；草稿不代表执行通过。</p>}
    <p className="muted">生成草稿需要生成模型。<a href="#/settings?tab=models">打开设置，配置模型连接与用途</a>；用到业务扩展时在<a href="#/plugins">插件页</a>检查对应能力，普通 App 无需业务扩展。</p>
    <form key={baseCase ? `${baseCase.caseId}:${baseCase.revision}` : "new"} onSubmit={(event) => {
      event.preventDefault();
      try {
        const params = verificationParams(new FormData(event.currentTarget), baseCase);
        setFormError("");
        void perform(() => controller.submit({...params,...(project ? {project} : {})}));
      } catch (error) { setFormError(error instanceof Error ? error.message : "验证参数无效"); }
    }}>
      <label>{baseCase ? "新增需求或修改目标" : "测试目标"}<textarea name="goal" required maxLength={8000} placeholder="例如：搜索空列表时显示空态，并确认请求命中给定 Mock。" /></label>
      <p>生成草稿所用源码项目：<code>{project || "未指定（由 Engine 校验配置）"}</code>；使用当前工作区上方明确填写的项目名。</p>
      <label>操作路径（可选）<textarea name="userPath" maxLength={12000} placeholder="打开搜索 → 输入关键词 → 提交 → 检查空态" /></label>
      <label>结构化预期（可选，JSON 对象）<textarea name="expected" spellCheck={false} placeholder={'{"emptyState":"暂无结果"}'} /></label>
      <label>给定 Mock scopes（可选，JSON 对象）<textarea name="mock" spellCheck={false} value={mock} onChange={(event) => setMock(event.target.value)} placeholder="留空由目标和接口依据提出草稿；{} 表示无给定 Mock" /></label>
      <button type="button" disabled={!online || view.busy} onClick={() => setMock(mockSource)}>使用当前编辑器的 Mock scopes</button>
      <label>需求/协议资料路径（可选，每行一个工作区相对路径）<textarea name="documentRefs" placeholder="docs/search.md" value={documentRefs} onChange={(event) => setDocumentRefs(event.target.value)} /></label>
      {baseCase && <label><input type="checkbox" name="clearDocumentRefs" />不继承原显式文件引用（上面填写新路径仍会使用）</label>}
      <PathPicker mode="document" root={workspaceRoot} scope={workspace} enabled={online && !view.busy}
        onPick={(paths) => setDocumentRefs((current) => appendPickedPaths(current, paths))}>添加需求/协议资料</PathPicker>
      <p className="muted">支持 Markdown、TXT、CSV、XLSX、DOCX、XMind 及 JSON/YAML/Protobuf 协议说明。文本文件及每份提取文本不超过 512 KiB，提取文本合计不超过 4 MiB；原文件合计不超过 64 MiB，压缩附件展开后也不超过 64 MiB。文件须已在 Engine 工作区内；模型只接收提取文本，图片等附件保留引用与指纹，未提取的内容会单独标明。</p>
      <DeviceChoices devices={devices} />
      <label>提交方式<select name="execute" value={submissionMode} onChange={event => setSubmissionMode(event.target.value)}><option value="run">生成草稿并验证</option><option value="draft">只生成待复核草稿</option></select></label>
      <p className="muted">只生成待复核草稿时无需选择设备；实际执行验证时必须选择设备。草稿不会产生测试通过结论。</p>
      <p className="muted">上下文均可不填。给定 Mock 会保留在本次草稿快照中；不会自动应用到其他手工抓包会话。业务通过由 UI、网络、后端和视觉检查项决定。</p>
      {formError && <p className="warning-text" role="alert">{formError}</p>}
      <button className="primary" disabled={!online || view.busy || submissionMode === "run" && !devices.length || !!view.locator && "request" in view.locator && view.requestState !== "complete"}>提交智能验证</button>
    </form>
    <VerificationDetails view={view} online={online} loadDraft={loadDraft} openRun={openRun} openReport={openReport} />
    {view.locator && <button type="button" disabled={!online || view.busy} onClick={() => void controller.refresh()}>读回当前任务状态</button>}
  </details></>;
}
