import { useEffect, useRef, useState } from "react";
import { deviceApplications } from "./run-applications";
import { ChevronRight, FileCode, ListChecks } from "lucide-react";
import type {
  DiagnosisGroup,
  FailureTriageEvidence,
  FailureTriage,
  InputComparison,
  RunCell,
  RunDeviceSnapshot,
  RunDiagnosis,
} from "../generated/protocol";
import { call } from "../bridge";
import { fileName } from "../report-download";
import { caseFileName, deviceName, formatDuration, needsRerun, rerunRun, runErrorCode } from "../run-submission";
import { useStudio } from "../StudioContext";
import { Button } from "../ui";
import { runStatus } from "../studio-state";
import "./RunIssues.css";

const groupGapLabel: Record<string, string> = {
  ATTEMPT_UNREADABLE: "尝试记录不可读",
  ATTEMPT_EVIDENCE_INCOMPLETE: "归档证据不完整",
  FAILED_STEP_UNAVAILABLE: "未定位到失败步骤",
  AUTHOR_FAILURE_UNREADABLE: "用例异常记录不可读",
  INPUT_EFFECT_UNAVAILABLE: "缺少输入执行回执",
  SCREENSHOT_UNAVAILABLE: "缺少截图证据",
  TREE_UNAVAILABLE: "缺少界面树证据",
  VALUES_OMITTED: "记录省略了输入值",
  CAPTURE_INCOMPLETE: "流量采集不完整",
  NETWORK_DECISIONS_UNAVAILABLE: "缺少逐条请求的匹配记录",
  OBSERVATION_LINK_UNPROVEN: "断言与观察的关联未证实",
  AUTHOR_FILTER_UNKNOWN: "用例声明的匹配条件未知",
  DEVICE_LOG_UNAVAILABLE: "缺少设备日志",
};

const inputStateLabel = {
  unchanged: "未变",
  changed: "已变更",
  unknown: "无法核实",
} as const;

const comparisonStatusLabel = {
  different: "发现差异",
  same: "与参照一致",
  unavailable: "无法比对",
} as const;

function memberTitle(cell: RunCell) {
  return cell.title || caseFileName(cell.casePath || cell.caseId);
}

function flatIssueRow(cell: RunCell, devices: readonly RunDeviceSnapshot[], onSelect: (cell: RunCell) => void) {
  const code = runErrorCode(cell.reason ?? "");
  return (
    <div className="s4-issue" key={`${cell.caseId}/${cell.deviceId}`}>
      <div>
        <strong>{memberTitle(cell)}</strong>
        <small>
          {runStatus(cell.status).label}
          {cell.failedStep > 0 && ` · 步骤 ${cell.failedStep}`}
          {/^[A-Z][A-Z0-9_]+$/.test(code) && ` · ${code}`}
        </small>
      </div>
      <div className="s4-issue-devices">
        <button type="button" onClick={() => onSelect(cell)}>
          {deviceName(cell.deviceId, devices)}<ChevronRight size={13} />
        </button>
      </div>
    </div>
  );
}

function groupInputs(group: DiagnosisGroup, inputs: RunDiagnosis["inputs"]) {
  const paths = Array.from(new Set(
    group.members.map(cell => cell.casePath).filter((path): path is string => Boolean(path)),
  ));
  if (!paths.length) {
    return <small className="s4-issue-meta">成员缺少用例路径，无法核实输入可比性</small>;
  }
  return (
    <small className="s4-issue-meta">
      {paths.map(path => {
        return <span key={path}>{inputLine(path, inputs[path], paths.length > 1)}</span>;
      })}
    </small>
  );
}

function inputLine(path: string, input: InputComparison | undefined, prefix: boolean) {
  if (!input) {
    return `${prefix ? caseFileName(path) + " · " : ""}${path} 的输入对比缺失，无法核实可比性`;
  }
  const changed = input.changedPaths;
  const unknown = input.unknownPaths;
  return (prefix ? caseFileName(path) + " · " : "")
    + `用例正文${inputStateLabel[input.source]} · 依赖${inputStateLabel[input.dependencies]}`
    + (changed.length ? ` · 变更 ${changed.slice(0, 3).join("、")}${changed.length > 3 ? ` 等 ${changed.length} 项` : ""}` : "")
    + (unknown.length ? ` · ${unknown.length} 项无法核实` : "");
}

function deviceArchiveLine(device: RunDeviceSnapshot, cells: RunCell[]) {
  const applications = deviceApplications(cells, device.deviceId);
  return `${device.deviceId} · ${device.platform || "平台未知"} · ${device.kind || "类型未知"}`
    + ` · ${device.model || "型号未知"} · ${device.osVersion || "系统版本未知"}`
    + ` · 应用 ${applications.join("、") || "未知"}`;
}

function evidenceEntries(evidence: FailureTriageEvidence | undefined) {
  if (!evidence) return [] as Array<{ label: string; path: string }>;
  return [
    { label: "截图", path: evidence.screenshot },
    { label: "界面树", path: evidence.tree },
    { label: "设备日志", path: evidence.deviceLog },
    { label: "日志状态", path: evidence.deviceLogStatus },
    { label: "流量", path: evidence.flows },
    { label: "用例异常", path: evidence.authorFailures },
  ].filter((entry): entry is { label: string; path: string } => Boolean(entry.path));
}

function GroupRerun({ workspace, runId, cells }: {
  workspace: string;
  runId: string;
  cells: Array<{ caseId: string; deviceId: string }>;
}) {
  const { navigate } = useStudio();
  const [state, setState] = useState<"idle" | "busy" | { rerun: string } | { error: string }>("idle");
  const pending = useRef(0);
  useEffect(() => {
    setState("idle");
    pending.current++;
  }, [workspace, runId, cells]);
  async function submit(mode: "current" | "reproduce") {
    const selection = cells.map(cell => ({ caseId: cell.caseId, deviceId: cell.deviceId }));
    if (!selection.length) return;
    const request = ++pending.current;
    setState("busy");
    try {
      const result = await rerunRun(workspace, { runId, mode, cells: selection });
      if (request === pending.current) setState({ rerun: result.runId });
    } catch (reason) {
      if (request === pending.current) setState({ error: reason instanceof Error ? reason.message : "复跑失败" });
    }
  }
  const disabled = state === "busy" || !cells.length || (typeof state === "object" && "rerun" in state);
  return (
    <div className="s4-issue-recheck">
      <Button size="sm" disabled={disabled} onClick={() => void submit("current")}>
        {state === "busy" ? "提交中…" : `用当前工作区复验本组 ${cells.length} 格`}
      </Button>
      <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void submit("reproduce")}>
        按原输入复现
      </Button>
      {typeof state === "object" && "rerun" in state && (
        <button type="button" className="s4-issue-rerun-status"
          onClick={() => navigate("runs", { workspaceId: workspace, runId: state.rerun })}>
          已提交 · 查看复跑 {state.rerun}<ChevronRight size={13} />
        </button>
      )}
      {typeof state === "object" && "error" in state && (
        <small className="s4-issue-rerun-status">{state.error}</small>
      )}
    </div>
  );
}

function DiagnosisGroupRow({ group, inputs, devices, workspace, runId, onSelect }: {
  group: DiagnosisGroup;
  inputs: RunDiagnosis["inputs"];
  devices: readonly RunDeviceSnapshot[];
  workspace: string;
  runId: string;
  onSelect: (cell: RunCell) => void;
}) {
  const lead = group.members[0];
  const comparison = group.comparison;
  const evidence = evidenceEntries(group.evidence);
  return (
    <div className="s4-issue">
      <div className="s4-issue-body">
        <strong>{lead ? memberTitle(lead) : group.code || group.category}</strong>
        <small>
          {(category as Record<string, string>)[group.category] ?? group.category}
          {group.code && ` · ${group.code}`}
          {group.step > 0 && ` · 失败步骤 ${group.step}`}
          {group.action && ` · ${group.action}`}
          {group.assertionKind && ` · ${group.assertionKind}`}
          {group.authorFailure && ` · ${authorStage[group.authorFailure.stage]}阶段`}
          {group.authorFailure?.messageCode && ` · ${group.authorFailure.messageCode}`}
          {group.authorFailure?.causeCode && ` · 原因码 ${group.authorFailure.causeCode}`}
        </small>
        {groupInputs(group, inputs)}
        {group.gaps.length > 0 && (
          <small>{group.gaps.map(gap => groupGapLabel[gap] ?? `缺少 ${gap}`).join(" · ")}</small>
        )}
        {evidence.length > 0 && (
          <small className="s4-issue-meta">
            证据
            {evidence.map((entry, index) => (
              <span key={entry.label} title={entry.path}>
                {index === 0 ? " " : ""}{entry.label} {fileName(entry.path)}
              </span>
            ))}
            {" · 点成员格查看原步骤"}
          </small>
        )}
        {comparison && (
          <small className="s4-fact-history">
            {comparisonStatusLabel[comparison.status]}
            {comparison.step !== undefined && ` · 首个差异步骤 ${comparison.step}`}
            {comparison.field && ` · ${comparison.field}`}
            {comparison.before !== undefined && comparison.after !== undefined
              && ` · ${comparison.before} → ${comparison.after}`}
            {" · "}{comparison.reason}
            {comparison.runId && ` · 参照 ${comparison.runId}`}
            {comparison.runId && comparison.attempt !== undefined && ` 第 ${comparison.attempt} 次`}
          </small>
        )}
        {group.nextCheck && <small>{group.nextCheck}</small>}
        <GroupRerun workspace={workspace} runId={runId} cells={group.members} />
      </div>
      <div className="s4-issue-devices">
        {group.members.map((cell, index) => (
          <button key={`${cell.caseId}/${cell.deviceId}/${cell.attempt ?? 0}`} type="button" title={cell.app?.packageId} onClick={() => onSelect(cell)}>
            {index === 0 && <span className="s4-issue-lead">代表</span>}
            {memberTitle(cell)} · {deviceName(cell.deviceId, devices)}<ChevronRight size={13} />
          </button>
        ))}
      </div>
    </div>
  );
}

export function RunIssues({ workspace, runId, active, cells, devices, onSelect }: {
  workspace: string;
  runId: string;
  active: boolean;
  cells: RunCell[];
  devices: readonly RunDeviceSnapshot[];
  onSelect: (cell: RunCell) => void;
}) {
  const failing = cells.filter(cell => needsRerun(cell.status));
  const [state, setState] = useState<{ diagnosis?: RunDiagnosis; error?: string }>();
  const result = active ? undefined : state;
  useEffect(() => {
    if (active || !workspace || !runId) return;
    let live = true;
    call("run.diagnose", workspace, { runId })
      .then(diagnosis => { if (live) setState({ diagnosis }); })
      .catch(reason => {
        if (live) setState({
          error: reason instanceof Error ? reason.message : "无法读取运行诊断",
        });
      });
    return () => { live = false; };
  }, [active, workspace, runId]);
  const diagnosis = result?.diagnosis;
  const error = result?.error ?? "";
  const groups = diagnosis?.runId === runId ? diagnosis.groups : [];
  const cellFor = (member: RunCell) => cells.find(cell =>
    cell.caseId === member.caseId && cell.deviceId === member.deviceId
    && (member.attempt === undefined || cell.attempt === member.attempt)) ?? member;
  const archivedDevices = diagnosis?.devices ?? [];
  const inputPaths = diagnosis ? Object.keys(diagnosis.inputs) : [];
  const pending = !active && !result;
  if (active && !failing.length) return null;
  return (
    <section className="s4-issues" aria-label="运行诊断">
      <h3><ListChecks size={15} />
        {failing.length || groups.length
          ? `待排查 · ${groups.length ? `${groups.length} 组` : `${failing.length} 格`}`
          : "运行诊断"}
      </h3>
      {diagnosis && (diagnosis.appBuild || diagnosis.appCommit) && (
        <small className="s4-issue-meta">
          归档应用版本
          {diagnosis.appBuild && ` · 构建 ${diagnosis.appBuild}`}
          {diagnosis.appCommit && ` · 提交 ${diagnosis.appCommit.slice(0, 12)}`}
        </small>
      )}
      {error && <div role="alert" className="s4-inline-error">{error}</div>}
      {diagnosis && groups.length > 0 && (
        <small className="s4-issue-meta">按相似现象分组，点击代表格核对证据。</small>
      )}
      {pending && <small className="s4-issue-meta">读取诊断中…</small>}
      {diagnosis && (inputPaths.length > 0 || archivedDevices.length > 0) && (
        <details className="s4-issue-compare">
          <summary>
            输入变化与归档设备
            {inputPaths.length > 0 && ` · ${inputPaths.length} 个用例路径`}
            {archivedDevices.length > 0 && ` · ${archivedDevices.length} 台设备`}
          </summary>
          <div className="s4-issue-compare-body">
            {inputPaths.map(path => (
              <small key={path}>{inputLine(path, diagnosis.inputs[path], true)}</small>
            ))}
            {archivedDevices.map(device => (
              <small key={device.deviceId}>{deviceArchiveLine(device, cells)}</small>
            ))}
          </div>
        </details>
      )}
      <div className="s4-issues-list">
        {groups.length > 0
          ? groups.map((group, index) => (
            <DiagnosisGroupRow
              key={index}
              group={group}
              inputs={diagnosis?.inputs ?? {}}
              devices={diagnosis?.devices ?? devices}
              workspace={workspace}
              runId={runId}
              onSelect={cell => onSelect(cellFor(cell))}
            />
          ))
          : failing.map(cell => flatIssueRow(cell, devices, onSelect))}
      </div>
    </section>
  );
}

const category = {
  storage: "存储", assertion: "断言", network: "网络", device: "设备操作",
  execution: "执行", unverified: "证据不足", none: "通过",
};

const aggregationReason = {
  overlap: "多次观察的请求范围重叠，无法直接累加。",
  differentConditions: "各批次的匹配条件不同，请分步核对。",
  nonContiguous: "各批次的请求序列不连续，请分步核对。",
  missing: "部分观察缺少匹配记录。",
  invalid: "部分观察的匹配记录无效。",
};

const authorStage = {
  beforeEach: "前置", body: "正文", afterEach: "收尾", fixture: "fixture", operation: "操作",
};

// Gaps already explained by a dedicated line or by the network counts block.
// Anything else still surfaces verbatim in the trailing gap line.
const factGapShown = new Set([
  "NETWORK_DECISIONS_UNAVAILABLE",
  "AUTHOR_FAILURE_UNREADABLE",
  "FAILED_STEP_UNAVAILABLE",
  "CAPTURE_INCOMPLETE",
  "INPUT_EFFECT_UNAVAILABLE",
  "OBSERVATION_LINK_UNPROVEN",
]);

function precedingInputEffect(effect?: "applied" | "not_applied" | "unknown") {
  if (effect === "applied") return "输入已发出";
  if (effect === "not_applied") return "输入未生效";
  if (effect === "unknown") return "输入结果未知";
  return "";
}

export function FailureSummary({ workspace, runId, cell, onStep, onFlow, onSource }: {
  workspace: string;
  runId: string;
  cell: RunCell;
  onStep: (index: number) => void;
  onFlow: (flowId: string) => void;
  onSource: (path: string) => void;
}) {
  const [triage, setTriage] = useState<FailureTriage>();
  const [error, setError] = useState("");
  const cellId = cell.caseId + "/" + cell.deviceId;
  const attempt = cell.attempt;
  useEffect(() => {
    let active = true;
    setTriage(undefined);
    setError("");
    call("run.triage", workspace, { runId, cellId, attempt })
      .then(value => { if (active) setTriage(value); })
      .catch(reason => { if (active) setError(reason instanceof Error ? reason.message : "无法读取失败证据"); });
    return () => { active = false; };
  }, [workspace, runId, cellId, attempt]);
  if (error) return <div role="alert" className="s4-inline-error">{error}</div>;
  const facts = triage?.facts;
  if (!facts) return null;
  const evidence = evidenceEntries(triage?.evidence);
  const observations = facts.observations;
  const source = facts.source && cell.casePath;
  const comparison = triage.comparison;
  const network = facts.network ?? observations?.network ?? observations?.detailNetwork;
  const detailStep = observations?.detailStep;
  const step = facts.step;
  const differenceStep = comparison?.step;
  const author = facts.authorFailure;
  const input = facts.precedingInput;
  const restGaps = facts.gaps.filter(gap => !factGapShown.has(gap));
  return (
    <section className="s4-failure-facts" aria-label="失败证据">
      <div className="s4-fact-heading">
        <strong>{category[facts.category]}</strong>
        {step && <button type="button" onClick={() => onStep(step)}>步骤 {step} · {facts.action}</button>}
        {source && <button type="button" onClick={() => onSource(source)}><FileCode size={13} />运行时源码</button>}
      </div>
      {evidence.length > 0 && (
        <div>
          <small>
            证据
            {evidence.map(entry => (
              <span key={entry.label} title={entry.path}> {entry.label} {fileName(entry.path)}</span>
            ))}
          </small>
        </div>
      )}
      {author && <div>
        用例异常 · {authorStage[author.stage] ?? author.stage}阶段
        {author.stage !== "body" && author.stage !== "fixture" && ` · 第 ${author.index + 1} 项`}
        {" · "}<code>{author.code}</code>
        {author.messageCode && <>{" · "}<code>{author.messageCode}</code></>}
        {author.causeCode && <>{" · 原因码 "}<code>{author.causeCode}</code></>}
        {author.diagnosticsTruncated && <small>异常信息过长，已截断。</small>}
      </div>}
      {input && <div>
        <button type="button" onClick={() => onStep(input.step)}>此前输入 · 步骤 {input.step} · {input.action}</button>
        {input.effect
          ? <span>执行器回执：{precedingInputEffect(input.effect)}</span>
          : <span>此归档无执行器回执字段，无法确认输入结果。</span>}
        {input.effect === "applied" && <small>请结合界面观察确认目标是否接收、页面是否变化。</small>}
        {input.effect === "unknown" && <small>回执未能确认输入结果，需看对应观察。</small>}
        {input.matchCount !== undefined && <small>匹配 {input.matchCount} 个目标{input.point && ` · 输入点 (${input.point.join(", ")})`}</small>}
      </div>}
      {facts.expected && facts.actual && <div>预期 <b>{facts.expected}</b>，实际 <b>{facts.actual}</b></div>}
      {observations && <div>
        <button type="button" onClick={() => onStep(observations.firstStep)}>
          {observations.relation === "declared" ? "断言引用" : "此前观察"} · 步骤 {observations.firstStep}–{observations.lastStep}
        </button>
        {" · "}{observations.count} 次
        {observations.durationMs !== undefined && " · " + formatDuration(observations.durationMs)}
        {observations.relation === "preceding" && <div>仅按步骤相邻，尚未确认断言使用了这些请求。</div>}
      </div>}
      {observations?.aggregationGap && <div>
        {aggregationReason[observations.aggregationGap]}
        {detailStep && <button type="button" onClick={() => onStep(detailStep)}>仅查看步骤 {detailStep} 的判定</button>}
      </div>}
      {network && <div>
        检查 {network.examined} 次 · 匹配 {network.matched} 次 · 无法核实 {network.uncertain} 次
        {!network.complete && " · 采集不完整"}
        {network.candidates.slice(0, 3).map((item, i) => (
          <button key={item.flowId + i} type="button" title={item.flowId} onClick={() => onFlow(item.flowId)}>
            {item.outcome === "matched" ? "匹配" : item.outcome === "uncertain" ? "待核实" : "排除"}
            {item.dimension && " · " + item.dimension}{item.error && " · " + item.error} #{item.flowId.slice(-6)}
          </button>
        ))}
      </div>}
      {!observations?.aggregationGap && facts.gaps.includes("NETWORK_DECISIONS_UNAVAILABLE") && <div>归档缺少逐条请求的匹配记录。</div>}
      {facts.gaps.includes("AUTHOR_FAILURE_UNREADABLE") && <div>用例异常记录无法读取。</div>}
      {facts.gaps.includes("FAILED_STEP_UNAVAILABLE") && <div>归档未定位到失败步骤。</div>}
      {restGaps.length > 0 && (
        <div><small>{restGaps.map(gap => groupGapLabel[gap] ?? gap).join(" · ")}</small></div>
      )}
      {comparison && <div className="s4-fact-history">
        {differenceStep && <button type="button" onClick={() => onStep(differenceStep)}>首个差异</button>}
        {comparison.reason}
        {comparison.runId && <small>参照 {comparison.runId} · 第 {comparison.attempt} 次</small>}
      </div>}
      <div>{facts.nextCheck}</div>
    </section>
  );
}
