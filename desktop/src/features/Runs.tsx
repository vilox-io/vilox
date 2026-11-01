import type { MethodParams } from "../generated/protocol";
import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  RunDeviceFailure,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
  NativeInput,
  AttemptAttachment,
  AuthorFailure,
  CheckResult,
  ModelReview,
  CaseDraftBase,
  Verdict,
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
import { cacheEvidence, cachedEvidence, EvidenceCacheWriteError, type EvidenceValue, type Report } from "../cache";
import { downloadReport, type ReportDownloadProgress } from "../report-download";
import { RunTrace } from "./RunTrace";
import { GoalTrace } from "./GoalTrace";
import { deviceLabel } from "../device-state";

export async function reviewRecordedCheck(workspace: string, attemptId: string, check: CheckResult, invoke: typeof call = call): Promise<string> {
  if (check.status === "not_run" || check.status === "skip" || check.assertion?.state !== "available")
    throw new Error("此检查没有可复核的已执行断言。");
  if (check.assertion.value || check.assertion.web)
    throw new Error("此检查的证据类型尚不支持模型复核。");
  const result = await invoke("model.review", workspace, { attemptId, obligationId: check.obligationId });
  if (!["pass", "fail", "unverified"].includes(result.status) || typeof result.publicExplanation !== "string")
    throw new Error("模型复核返回了无效结果。");
  return `${result.status} · ${result.publicExplanation}`;
}

const authorStages: Record<AuthorFailure["stage"], string> = {
  beforeEach: "前置步骤 beforeEach",
  body: "用例正文 body",
  afterEach: "后置步骤 afterEach",
  fixture: "fixture 收尾",
  operation: "作者操作 operation",
};

function VerdictBadge({ verdict, state = "incomplete" }: { verdict?: Verdict; state?: string }) {
  const preparationFailed = verdict?.headline === "incomplete" && verdict.reasons.includes("prepare_failed");
  return <Badge state={preparationFailed ? "fail" : verdict?.headline ?? state}>
    {preparationFailed ? "准备失败" : undefined}
  </Badge>;
}

function validRegion(bounds?: readonly number[]): bounds is readonly number[] {
  return !!bounds && bounds.length === 4 && bounds.every((value) => Number.isSafeInteger(value) && value >= 0) &&
    bounds[2] > bounds[0] && bounds[3] > bounds[1];
}
function regionDescription(bounds: readonly number[]) {
  return `左 ${bounds[0]}、上 ${bounds[1]}、右 ${bounds[2]}、下 ${bounds[3]}（${bounds[2] - bounds[0]} × ${bounds[3] - bounds[1]} 像素）`;
}

// Bounds refer to the original screenshot. A viewBox clips that same
// evidence without inventing another screenshot or changing its content hash.
export function ScreenshotRegion({ source, bounds, width, height, name }: {
  source: string; bounds: readonly number[]; width: number; height: number; name: string;
}) {
  if (!validRegion(bounds) || !Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0 || bounds[2] > width || bounds[3] > height)
    return <p className="warning-text">附件范围超出原截图，裁剪预览不可用。</p>;
  return <svg className="report-screenshot-region" role="img" aria-label={`${name} · 原截图的附件区域`}
    viewBox={`${bounds[0]} ${bounds[1]} ${bounds[2] - bounds[0]} ${bounds[3] - bounds[1]}`}
    width={bounds[2] - bounds[0]} height={bounds[3] - bounds[1]} overflow="hidden">
    <title>{`${name} · 附件区域 ${regionDescription(bounds)}`}</title>
    <image href={source} width={width} height={height} />
  </svg>;
}
function ScreenshotEvidence({ base64, attachment }: { base64: string; attachment?: AttemptAttachment }) {
  const [size, setSize] = useState<{ width: number; height: number } | null>(null);
  const [imageError, setImageError] = useState(false);
  const source = "data:image/png;base64," + base64;
  const bounds = attachment?.bounds;
  const region = validRegion(bounds) ? bounds : null;
  const canCrop = !!(region && size && region[2] <= size.width && region[3] <= size.height && !imageError);
  return <figure className="report-screenshot">
    {bounds && <figcaption>
      {region ? `附件区域（原截图像素）：${regionDescription(region)}。` : "附件区域元数据无效。"}
      {canCrop ? "下方显示该区域预览；证据引用和 SHA-256 仍属于原截图。" : "当前显示原截图，不是单独裁剪图。"}
    </figcaption>}
    {canCrop && size && region && <ScreenshotRegion source={source} bounds={region} width={size.width} height={size.height} name={attachment?.name ?? "附件"} />}
    {region && size && !canCrop && !imageError && <p className="warning-text">附件范围超出原截图，未生成裁剪预览。</p>}
    {imageError && <p className="warning-text">原截图无法显示，附件区域预览不可用。</p>}
    <img hidden={canCrop} src={source} alt="封存的原截图（不是单独裁剪图）"
      onLoad={(event) => setSize({ width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight })}
      onError={() => setImageError(true)} />
    {canCrop && <details><summary>查看原截图</summary><img src={source} alt="附件所引用的完整原截图" /></details>}
  </figure>;
}

// The same input appears in both the run ledger and its sealed attempt. Keep
// one timeline entry, using the ledger's final fact for that input identity.
function reportNativeInputs(report: Report) {
  const inputs = new Map<string, NativeInput>();
  for (const attempt of report.attempts)
    for (const input of attempt.inputs) inputs.set(input.inputId, input);
  for (const input of report.nativeInputs) inputs.set(input.inputId, input);
  return [...inputs.values()].sort((a, b) =>
    a.createdAt === b.createdAt
      ? a.inputId.localeCompare(b.inputId)
      : a.createdAt.localeCompare(b.createdAt),
  );
}
function inputState(input: NativeInput) {
  return input.settlement === "settled_ok"
    ? "pass"
    : input.settlement === "settled_error"
      ? "fail"
      : "undetermined";
}
function inputResult(input: NativeInput) {
  if (input.settlement === "interrupted") return "本次执行中断";
  if (input.settlement === "running") return "执行中";
  if (input.settlement === "settled_ok") return "执行完成";
  if (input.settlement === "settled_error") return "执行失败";
  if (input.settlement === "rejected_before_effect") return "生效前拒绝";
  return "未发送";
}
const nativeDiagnosticStages: Record<NonNullable<NativeInput["diagnostic"]>["stage"], string> = {
  dispatch: "请求派发", reply: "回执校验", state: "执行归属", persist: "记录持久化",
};
const deviceFailureStages: Record<RunDeviceFailure["stage"], string> = {
  admission: "设备接入", control: "设备连接", network: "网络准备", install: "App 安装", target: "运行目标",
};
function ReportNativeTimeline({ report, inputs }: { report: Report; inputs: NativeInput[] }) {
  const deviceName = (id: string) =>
    deviceLabel(report.devices?.find((device) => device.deviceId === id), id);
  const attemptName = (id: string) => {
    const attempt = report.attempts.find((item) => item.attemptId === id);
    return attempt ? `第 ${attempt.index + 1} 次尝试 · ${attempt.testId}` : id;
  };
  return (
    <details className="panel">
      <summary>运行原生时间线 · {inputs.length} 条</summary>
      <p className="muted">包括运行准备、各次尝试与重试前重置；相同输入只记录一次。</p>
      <ol className="timeline">
        {inputs.map((input) => {
          const origin = report.nativeInputOrigins.find((item) => item.inputId === input.inputId);
          const attemptId = origin?.attemptId ?? input.attemptId;
          return (
            <li key={input.inputId} data-input-id={input.inputId}>
              <span className={"timeline-dot " + inputState(input)} />
              <time>{date(input.createdAt)}</time>
              <strong>{input.operation}</strong>
              <p>{deviceName(input.deviceId)} · {attemptId ? attemptName(attemptId) : "运行层"}{origin?.purpose ? ` · ${origin.purpose}` : ""}</p>
              <p>{inputResult(input)} · <span className="mono">{input.inputId}</span></p>
              <p className="muted">{input.execution ? `原生调用：${input.execution.status} · ${input.execution.code ?? ""}` : input.receipt ? `平台工具：${input.receipt.terminalBasis ?? input.receipt.outcome}` : `执行回执：未返回${input.errorCode ? ` · ${input.errorCode}` : ""}`}</p>
              {input.diagnostic && <p className="warning-text">失败阶段：{nativeDiagnosticStages[input.diagnostic.stage]}，原始原因见详情。</p>}
              <details>
                <summary>回执与归属详情</summary>
                <pre>{json({
                  inputId: input.inputId,
                  ownerId: input.ownerId,
                  deviceId: input.deviceId,
                  attemptId: input.attemptId,
                  epoch: input.epoch,
                  origin,
                  studioState: input.studioState,
                  settlement: input.settlement,
                  certaintyMode: input.certaintyMode,
                  receipt: input.receipt,
                  execution: input.execution,
                  sessionId: input.sessionId,
                  errorCode: input.errorCode,
                  diagnostic: input.diagnostic,
                  releaseProofRef: input.releaseProofRef,
                })}</pre>
              </details>
            </li>
          );
        })}
      </ol>
      {!inputs.length && <p className="muted">此运行没有已记录的原生输入。</p>}
      {!!report.retryLinks.length && (
        <>
          <h3>重试因果</h3>
          {report.retryLinks.map((link) => {
            const reset = inputs.find((input) => input.inputId === link.baselineInputId);
            return (
              <div className="check-card" key={link.attemptId} data-retry-attempt={link.attemptId}>
                <strong>{deviceName(link.deviceId)} · {link.testId}</strong>
                <p>{attemptName(link.previousAttemptId)} → {link.reason === "connection" ? "连接恢复后从头执行" : "断言失败后重试"} → {attemptName(link.attemptId)}</p>
                <p className={!link.baselineInputId || reset?.settlement === "settled_ok" ? "muted" : "warning-text"}>
                  {link.baselineInputId
                    ? reset ? `${inputResult(reset)} · ${reset.execution?.code ?? reset.receipt?.terminalBasis ?? "平台调用已返回"}` : "关联的重置记录不可用"
                    : "新尝试重新运行 fixtures 和 beforeEach；原尝试保留。"}
                </p>
                <details><summary>重试关联详情</summary><pre>{json(link)}</pre></details>
              </div>
            );
          })}
        </>
      )}
    </details>
  );
}
export function RunTable({
  runs,
  open,
}: {
  runs: Run[];
  open: (r: Run) => void;
}) {
  if (!runs.length)
    return (
      <Empty
        title="还没有运行记录"
        detail="冻结用例后发起回归，或从设备页开始观察与录制。"
      />
    );
  return (
    <div className="table-scroll">
      <table>
        <thead>
          <tr>
            <th>结果 / 状态</th>
            <th>运行</th>
            <th>设备</th>
            <th>创建时间</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {runs.map((r) => (
            <tr key={r.runId} data-search={r.runId + " " + r.kind}>
              <td>
                <Badge state={r.verdict?.headline ?? r.lifecycle} />
              </td>
              <td>
                <strong>
                  {r.kind === "exploration"
                    ? "自然语言探索"
                    : r.kind === "draft"
                      ? "草稿试验"
                      : r.kind === "qualification"
                        ? "无需 AI 服务复跑验证"
                      : "冻结版本回归"}
                </strong>
                <small className="mono">{r.runId.slice(-12)}</small>
              </td>
              <td>{r.deviceIds.length} 台</td>
              <td>{date(r.createdAt)}</td>
              <td>
                <button className="subtle" onClick={() => open(r)}>
                  {r.sealedAt ? "打开报告 →" : "查看执行 →"}
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
export type ReportProtection = { state: "pending" | "protected" | "unprotected"; expiresAt?: string; error?: string };
type ReportLease = { leaseId: string; workspaceId: string; runId: string; expiresAt: string };
type ReportLeaseArgs = [method: "report.open", params: MethodParams<"report.open">] |
  [method: "report.renew", params: MethodParams<"report.renew">] |
  [method: "report.close", params: MethodParams<"report.close">];
export function protectReport(workspace: string, runId: string, changed: (value: ReportProtection) => void, io = {
  invoke: (...[method, params]: ReportLeaseArgs) => method === "report.open" ? call(method, workspace, params)
    : method === "report.renew" ? call(method, workspace, params) : call(method, workspace, params),
  schedule: (callback: () => void, ms: number) => setTimeout(callback, ms),
  clear: (timer: ReturnType<typeof setTimeout>) => clearTimeout(timer),
  now: () => Date.now(),
}) {
  let disposed = false, failed = false, leaseId = "";
  let renewal: ReturnType<typeof setTimeout> | undefined, expiry: ReturnType<typeof setTimeout> | undefined;
  const closed = new Set<string>();
  function clearTimers() {
    if (renewal !== undefined) io.clear(renewal);
    if (expiry !== undefined) io.clear(expiry);
    renewal = expiry = undefined;
  }
  function close(id: string) {
    if (closed.has(id)) return;
    closed.add(id);
    void io.invoke("report.close", { leaseId: id }).catch(() => {});
  }
  function fail(error: unknown) {
    if (disposed || failed) return;
    failed = true;
    clearTimers();
    changed({ state: "unprotected", error: error instanceof Error ? error.message : "证据保留保护不可用" });
  }
  function validate(value: ReportLease, expected?: string) {
    if (!value || typeof value.leaseId !== "string" || !value.leaseId || value.workspaceId !== workspace || value.runId !== runId ||
        expected !== undefined && value.leaseId !== expected || !Number.isFinite(Date.parse(value.expiresAt)) || Date.parse(value.expiresAt) <= io.now())
      throw new Error("证据保留保护回执身份或到期时间无效");
    return value;
  }
  function protectedUntil(value: ReportLease) {
    clearTimers();
    changed({ state: "protected", expiresAt: value.expiresAt });
    expiry = io.schedule(() => fail(new Error("证据保留保护已到期；未确认续约")), Date.parse(value.expiresAt) - io.now());
    renewal = io.schedule(() => {
      renewal = undefined;
      void io.invoke("report.renew", { leaseId }).then((renewed) => {
        if (!disposed && !failed) protectedUntil(validate(renewed, leaseId));
      }).catch(fail);
    }, Math.min(30000, Math.max(1, (Date.parse(value.expiresAt) - io.now()) / 2)));
  }
  changed({ state: "pending" });
  void io.invoke("report.open", { runId }).then((value) => {
    const valid = validate(value);
    leaseId = valid.leaseId;
    if (disposed) close(leaseId);
    else protectedUntil(valid);
  }).catch(fail);
  return () => { disposed = true; clearTimers(); if (leaseId) close(leaseId); };
}
export function ReportProtectionNotice({ protection }: { protection: ReportProtection }) {
  return <p className={protection.state === "unprotected" ? "warning-text" : "muted"} role="status" data-report-protection={protection.state}>
    {protection.state === "pending" ? "正在申请当前报告的证据保留保护…" : protection.state === "protected"
      ? `当前报告证据保留保护有效，已确认至 ${date(protection.expiresAt)}。`
      : `当前报告没有证据保留保护：${protection.error ?? "保护不可用"}。证据可能按保留规则清理；封存结果未改变，未自动重试。`}
  </p>;
}
export async function openCurrentEvidence({ workspace, evidenceId, online, current, opened, unavailable, cacheUnavailable }: {
  workspace: string; evidenceId: string; online: boolean; current: () => boolean;
  opened: (value: EvidenceValue) => void; unavailable: (message: string) => void; cacheUnavailable: (message: string) => void;
}, io = {
  read: (workspace: string, evidenceId: string) => call("evidence.read", workspace, { evidenceId }),
  remember: cacheEvidence,
  cached: cachedEvidence,
}) {
  if (!current()) return;
  try {
    let cacheWarning = "";
    let value = online ? await io.read(workspace, evidenceId) : await io.cached(evidenceId);
    if (!current()) return;
    if (value.item.evidenceId !== evidenceId || value.item.workspaceId !== workspace)
      throw new Error("证据身份与当前报告工作区不一致");
    if (online) {
      try {
        value = await io.remember(value);
      } catch (error) {
        if (!(error instanceof EvidenceCacheWriteError)) throw error;
        value = error.evidence;
        cacheWarning = error.message;
      }
      if (!current()) return;
      if (value.item.evidenceId !== evidenceId || value.item.workspaceId !== workspace)
        throw new Error("已校验证据身份与当前报告工作区不一致");
    }
    if (current()) opened(value);
    if (cacheWarning && current()) cacheUnavailable(cacheWarning);
  } catch (error) {
    if (current()) unavailable(error instanceof Error ? error.message : "证据未保存");
  }
}
export function GeneratedDraftLink({ attempt, workspace, reportWorkspace, online, openDraft }: {
  attempt: Attempt; workspace: string; reportWorkspace: string; online: boolean;
  openDraft?: (workspaceId: string, reference: CaseDraftBase) => void;
}) {
  const reference = attempt.generatedDraft;
  if (!reference) return null;
  const valid = reportWorkspace === workspace && !!reference.caseId && Number.isSafeInteger(reference.revision) && reference.revision > 0;
  return <section className="notice notice-block" aria-label="探索生成草稿">
    <p>本次探索生成 <code>{reference.caseId}</code> · 原始 r{reference.revision}</p>
    <p>只记录当时的操作路径；探索完成及后续编辑均不代表业务验证通过。</p>
    {!online && <p>执行引擎离线，暂时无法核对并打开当前草稿。</p>}
    {!valid && <p className="warning-text">草稿来源身份与当前工作区不一致，无法打开。</p>}
    <button disabled={!online || !valid || !openDraft} onClick={() => openDraft?.(reportWorkspace, { caseId: reference.caseId, revision: reference.revision })}>
      打开本次探索草稿 r{reference.revision}
    </button>
  </section>;
}

export function ReportView({
  report,
  online,
  workspace,
  perform,
  back,
  openDraft,
}: {
  report: Report;
  online: boolean;
  workspace: string;
  perform: Perform;
  back: () => void;
  openDraft?: (workspaceId: string, reference: CaseDraftBase) => void;
}) {
  const offlineProtection: ReportProtection = { state: "unprotected", error: "执行引擎离线，仅可读取本机已保存内容" };
  const [protection, setProtection] = useState<ReportProtection>(online ? { state: "pending" } : offlineProtection);
  useEffect(() => {
    if (!online) { setProtection(offlineProtection); return; }
    return protectReport(workspace, report.run.runId, setProtection);
  }, [online, workspace, report.run.runId]);
  const [selected, setSelected] = useState<Attempt>(report.attempts[0]);
  const [evidence, setEvidence] = useState<{
    item: EvidenceItem;
    base64: string;
    attachment?: AttemptAttachment;
  } | null>(null);
  const [unavailable, setUnavailable] = useState("");
  const [evidenceCacheWarning, setEvidenceCacheWarning] = useState("");
  const [review, setReview] = useState("");
  const [download, setDownload] = useState<ReportDownloadProgress | null>(null);
  const [downloading, setDownloading] = useState(false);
  const downloadBusy = useRef(false);
  const downloadAbort = useRef<AbortController | null>(null);
  const downloadScope = useRef({ key: "", revision: 0, mounted: true });
  const downloadKey = [workspace, report.run.runId, online].join("\n");
  if (downloadScope.current.key !== downloadKey) downloadScope.current = {
    key: downloadKey, revision: downloadScope.current.revision + 1, mounted: true,
  };
  useEffect(() => {
    downloadScope.current.mounted = true;
    return () => { downloadScope.current.mounted = false; downloadScope.current.revision++; downloadAbort.current?.abort(); };
  }, []);
  useEffect(() => {
    downloadAbort.current?.abort(); downloadAbort.current = null;
    downloadBusy.current = false;
    setDownloading(false);
    setDownload(null);
  }, [downloadKey]);
  function exportReport() {
    if (!online || downloadBusy.current) return;
    const revision = downloadScope.current.revision;
    const current = () => downloadScope.current.mounted && downloadScope.current.revision === revision;
    downloadBusy.current = true;
    const abort = new AbortController(); downloadAbort.current = abort;
    setDownloading(true);
    setDownload(null);
    void perform(async () => {
      try { return await downloadReport(workspace, report.run.runId, current, (progress) => { if (current()) setDownload(progress); }, undefined, abort.signal); }
      catch (error) { if (current()) { setDownload(null); throw error; } }
    }).finally(() => {
      if (downloadAbort.current === abort) downloadAbort.current = null;
      if (current()) { downloadBusy.current = false; setDownloading(false); }
    });
  }
  const evidenceRequest = useRef(0);
  const evidenceScope = useRef({ key: "", revision: 0 });
  const evidenceKey = [workspace, report.run.runId, online, selected?.attemptId].join("\n");
  if (evidenceScope.current.key !== evidenceKey)
    evidenceScope.current = { key: evidenceKey, revision: evidenceScope.current.revision + 1 };
  useEffect(() => {
    setEvidence(null); setUnavailable(""); setEvidenceCacheWarning("");
  }, [evidenceKey]);
  useEffect(() => () => { evidenceRequest.current++; }, []);
  const nativeInputs = reportNativeInputs(report);
  async function openEvidence(id: string, attachment?: AttemptAttachment) {
    const request = ++evidenceRequest.current;
    const revision = evidenceScope.current.revision;
    const current = () => evidenceRequest.current === request && evidenceScope.current.revision === revision;
    setUnavailable("");
    setEvidenceCacheWarning("");
    setEvidence(null);
    await openCurrentEvidence({ workspace, evidenceId: id, online, current,
      opened: (value) => setEvidence({ ...value, attachment }), unavailable: setUnavailable, cacheUnavailable: setEvidenceCacheWarning });
  }
  return (
    <>
      <ReportProtectionNotice protection={online ? protection : offlineProtection} />
      {!!report.evidenceIssues?.length && (
        <p className="warning-text" role="status">
          封存时有 {report.evidenceIssues.length} 项证据不可用或校验未通过。原始尝试记录保留；必需证据缺失会使运行保持未决。
        </p>
      )}
      <div className="report-heading">
        <button className="subtle" onClick={back}>
          ← 返回运行
        </button>
        <Badge state={report.run.verdict?.headline ?? "undetermined"} />
        <div className="actions">
          <button
            disabled={!online}
            onClick={() =>
              void perform(
                () =>
                  call("report.brief", workspace, {
                    runId: report.run.runId,
                    attemptId: selected?.attemptId,
                  }),
                "修复提案已写入工作区 .vilox/briefs；未修改源码。",
              )
            }
          >
            生成修复提案
          </button>
          <button
            disabled={!online || downloading}
            onClick={exportReport}
          >
            {downloading ? "正在准备报告下载…" : "导出报告"}
          </button>
          {downloading && <button onClick={() => downloadAbort.current?.abort()}>取消报告保存</button>}
        </div>
      </div>
      {download && <p className="muted" role="status" data-report-download={download.phase}>
        {download.phase === "preparing" ? "正在生成报告归档…" : download.phase === "reading"
          ? `正在校验报告分块：${download.received} / ${download.byteLength} bytes。`
          : download.phase === "completed" ? `报告已保存：${download.path}`
          : download.phase === "cancelled" ? "已取消报告保存。"
          : `报告下载已开始：${download.fileName}；请查看浏览器下载结果确认是否保存完成。`}
        {download.sha256 && <> 归档 SHA-256：<code>{download.sha256}</code></>}
      </p>}
      <p className="muted">
        封存于 {date(report.sealedAt)} ·{" "}
        {online ? "已校验清单" : "本机保存的封存版本，仅只读"}
      </p>
      {report.definition?.selectedProject && <section className="notice" aria-label="封存项目身份">
        <strong>封存项目：{report.definition.selectedProject.name}</strong> · {report.definition.selectedProject.platform}
        {!!report.definition.selectedProject.deviceIds?.length && <p>固定设备范围：{report.definition.selectedProject.deviceIds.join("、")}</p>}
        <p>来自该 definition 的 selectedProject；当前编辑器的项目输入不会改变此身份。</p>
      </section>}
      {!!report.run.deviceFailures?.length && <section className="panel" aria-label="设备与网络准备失败">
        <h3>设备与网络准备</h3>
        {report.run.deviceFailures.map(failure => <div className="check-card" key={failure.deviceId + ":" + failure.stage + ":" + failure.at}>
          <strong>{deviceLabel(report.devices?.find(device => device.deviceId === failure.deviceId), failure.deviceId)} · {deviceFailureStages[failure.stage]}</strong>
          <p className="warning-text">{failure.code}</p>
          <details><summary>原始诊断</summary><pre>{failure.causes.join("\n")}</pre></details>
        </div>)}
      </section>}
      <ReportNativeTimeline report={report} inputs={nativeInputs} />
      {report.qualification && <section className="panel">
        <h3>{report.qualification.status === "qualified" ? "测试驱动无需模型复跑：已验证" : "测试驱动无需模型复跑：未通过验证"}</h3>
        <p>用例 {report.qualification.caseId} · r{report.qualification.revision}。只适用于本报告实际覆盖的设备与环境；不自动接受基线。</p>
        <ul>{report.qualification.coverage.map(row => <li key={`${row.testId}:${row.deviceId}`}>
          {deviceLabel(report.devices?.find(device => device.deviceId === row.deviceId), row.deviceId)} · {row.state} · 完整尝试 {row.attempts} 次
        </li>)}</ul>
      </section>}
      {report.matrix && report.devices && (
        <div className="panel table-scroll">
          <table>
            <thead>
              <tr>
                <th>用例 × 设备</th>
                {report.devices.map((device) => (
                  <th key={device.deviceId} title={device.deviceId}>
                    {deviceLabel(device)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {Array.from(new Set(report.matrix.map((row) => row.testId))).map(
                (testId) => (
                  <tr key={testId}>
                    <td>
                      {
                        report.matrix?.find((row) => row.testId === testId)
                          ?.title
                      }
                    </td>
                    {report.devices?.map((device) => {
                      const row = report.matrix?.find(
                        (row) =>
                          row.testId === testId &&
                          row.deviceId === device.deviceId,
                      );
                      const notApplicable = row?.status === "skip" || row?.applicable === false;
                      return (
                        <td key={device.deviceId}>
                          {notApplicable ? <span title="不计入这台设备的必测项"><Badge state="skip">平台不适用</Badge></span> : <VerdictBadge verdict={row?.verdict} state={row?.status === "queued" || row?.status === "running" ? row.status : "incomplete"} />}
                        </td>
                      );
                    })}
                  </tr>
                ),
              )}
            </tbody>
          </table>
        </div>
      )}
      <div className="attempt-tabs">
        {report.attempts.map((a) => (
          <button
            key={a.attemptId}
            className={selected?.attemptId === a.attemptId ? "selected" : ""}
            onClick={() => {
              evidenceRequest.current++;
              setSelected(a);
              setEvidence(null);
              setUnavailable("");
            }}
          >
            <VerdictBadge verdict={a.verdict} state={a.lifecycle} />
            {deviceLabel(report.devices?.find((device) => device.deviceId === a.deviceId), a.deviceId)}{" "}
            · 第 {a.index + 1} 次
          </button>
        ))}
      </div>
      {selected ? (
        <>
          <RunTrace key={workspace+":"+report.run.runId+":"+selected.attemptId} workspace={workspace} runId={report.run.runId} attemptId={selected.attemptId} online={online} />
          <GoalTrace goals={report.goals ?? []} devices={report.devices} attemptId={selected.attemptId} />
          {selected.lifecycle === "prepare_failed" && <p className="warning-text" role="status">
            准备阶段失败，本次用例步骤和断言未执行。尝试证据记录了具体阶段与原因。
          </p>}
          {selected.generatedDraft && <GeneratedDraftLink attempt={selected} workspace={workspace} reportWorkspace={report.workspaceId} online={online} openDraft={openDraft} />}
          <div className="dimension-row">
            <Badge
              state={selected.lifecycle === "completed" ? "pass" : "incomplete"}
            >
              生命周期：{names[selected.lifecycle] ?? selected.lifecycle}
            </Badge>
            <Badge
              state={
                selected.checks.length === 0 ? "unverified" : selected.checks.some((c) => c.required && c.status !== "pass")
                  ? "undetermined"
                  : "pass"
              }
            >
              检查项：
              {selected.checks.filter((c) => c.status === "pass").length}/
              {selected.checks.length}
              {selected.checks.length === 0 && " · 未验证（无检查项）"}
            </Badge>
            <Badge
              state={
                nativeInputs.some((i) =>
                  i.settlement.startsWith("unknown") &&
                  (!i.attemptId || i.attemptId === selected.attemptId) &&
                  i.deviceId === selected.deviceId,
                )
                  ? "undetermined"
                  : "pass"
              }
            >
              输入确定性
            </Badge>
            <Badge state={selected.evidenceComplete ? "pass" : "undetermined"}>
              证据：{selected.evidenceComplete ? "封存时完整" : "不完整"}
            </Badge>
            <Badge
              state={
                selected.cleanup.some((c) => c.status !== "closed")
                  ? "undetermined"
                  : "pass"
              }
            >
              清理
            </Badge>
          </div>
          <div className="report-layout">
            <section className="panel">
              <h2>检查项</h2>
              {selected.checks.map((c) => (
                <div className="check-card" key={c.obligationId}>
                  <Badge
                    state={
                      c.status === "pass"
                        ? "pass"
                        : c.status === "fail"
                          ? "fail"
                          : "undetermined"
                    }
                  />
                  <strong>{c.obligationId}</strong>
                  <small>
                    {c.required ? "必选" : "可选"} · {c.source} · {c.method}
                  </small>
                  {c.afterUnknownInput && (
                    <p className="warning-text">
                      发生在未知输入之后，不作为干净结论。
                    </p>
                  )}
                  {c.message && <p>{c.message}</p>}
                  <div className="actions">
                    {c.evidenceRefs?.map((id) => (
                      <button
                        className="subtle"
                        key={id}
                        onClick={() => void openEvidence(id)}
                      >
                        查看证据 {id.slice(-4)}
                      </button>
                    ))}
                    <button
                      className="subtle"
                      disabled={!online || !c.evidenceRefs?.length || c.status === "not_run" || c.status === "skip" || c.assertion?.state !== "available" || !!c.assertion.value || !!c.assertion.web}
                      title={c.assertion?.state !== "available" ? "此检查没有可复核的已执行断言。" : c.assertion.value || c.assertion.web ? "此检查的证据类型尚不支持模型复核。" : "仅复核固定断言与对应证据；不改变封存结论。"}
                      onClick={() =>
                        void perform(async () => {
                          setReview(await reviewRecordedCheck(workspace, selected.attemptId, c));
                        }, "只读复核另行记录，不改变封存结论。")
                      }
                    >
                      只读模型复核
                    </button>
                  </div>
                </div>
              ))}
              {!selected.checks.length && (
                <p className="muted">没有业务检查。探索完成不表示通过。</p>
              )}
              {review && (
                <div className="notice">模型复核（独立注释）：{review}</div>
              )}
              {!!selected.authorFailures?.length && <section className="report-author-failures" aria-label="作者执行失败">
                <h3>作者执行失败</h3>
                <p className="muted">以下为封存的阶段、序号和错误代码，不显示私有异常文本。</p>
                {selected.authorFailures.map((failure, index) => <div className="check-card" key={index} data-author-failure-stage={failure.stage}>
                  <strong>{authorStages[failure.stage]}</strong>
                  <small>第 {failure.index + 1} 项 · <code>{failure.code}</code></small>
                </div>)}
              </section>}
              {!!selected.evidenceRefs?.length && <section aria-label="本次尝试证据">
                <h3>本次尝试证据</h3>
                <div className="actions">{Array.from(new Set(selected.evidenceRefs)).map(id => <button
                  className="subtle" key={id} onClick={() => void openEvidence(id)}
                >查看尝试证据 {id.slice(-8)}</button>)}</div>
              </section>}
              {!!selected.attachments?.length && <section className="report-attachments" aria-label="本次尝试附件">
                <h3>本次尝试附件</h3>
                {selected.attachments.map((attachment, index) => <div className="check-card" key={index} data-attachment-id={attachment.evidenceId}>
                  <strong>{attachment.name}</strong>
                  <small>{attachment.contentType} · <span className="mono">{attachment.evidenceId}</span></small>
                  {attachment.bounds && <p>{validRegion(attachment.bounds) ? `原截图附件区域：${regionDescription(attachment.bounds)}` : "附件区域元数据无效；不能作为裁剪图展示。"}</p>}
                  <button className="subtle" onClick={() => void openEvidence(attachment.evidenceId, attachment)}>查看附件：{attachment.name}</button>
                </div>)}
                {!online && <p className="muted">离线可查看本机已保存且校验通过的证据。</p>}
              </section>}
            </section>
            <section className="panel">
              <h2>本次尝试资源收尾</h2>
              {selected.cleanup.length ? (
                selected.cleanup.map((c) => (
                  <div key={c.resourceId} className="closure">
                    <Badge
                      state={c.status === "closed" ? "pass" : "undetermined"}
                    />
                    {c.kind}
                    <small>{c.reason ?? c.status}</small>
                  </div>
                ))
              ) : (
                <p className="muted">此尝试没有未结算的收尾记录。</p>
              )}
            </section>
            <aside className="panel evidence-view">
              <h2>证据查看器</h2>
              {evidenceCacheWarning && <p className="warning-text" role="status" data-evidence-cache="unavailable">{evidenceCacheWarning}</p>}
              {unavailable && (
                <p className="warning-text">
                  {unavailable}。缺失对象不会被补造。
                </p>
              )}
              {evidence ? (
                <>
                  <p>
                    {evidence.item.kind}
                  </p>
                  {evidence.item.kind === "screenshot" ? (
                    <ScreenshotEvidence key={evidence.item.evidenceId + ":" + (evidence.attachment?.bounds?.join(",") ?? "full")} base64={evidence.base64} attachment={evidence.attachment} />
                  ) : (
                    <pre>
                      {new TextDecoder().decode(
                        Uint8Array.from(atob(evidence.base64), (c) =>
                          c.charCodeAt(0),
                        ),
                      )}
                    </pre>
                  )}
                  <small className="mono">SHA-256 {evidence.item.hash}</small>
                </>
              ) : (
                <Empty
                  title="选择一份证据"
                  detail="截图、元素树、请求与原生回执分别记录。"
                />
              )}
            </aside>
          </div>
        </>
      ) : (
        <Empty
          title="没有已封存的尝试"
          detail="请查看运行层面的准备和恢复原因。"
        />
      )}
      <details className="panel">
        <summary>报告清单与运行收尾</summary>
        <pre>
          {json({
            manifestHash: report.manifestHash,
            nativeScope: report.nativeScope,
            verdict: report.run.verdict,
            cleanup: report.run.cleanup,
          })}
        </pre>
      </details>
    </>
  );
}
