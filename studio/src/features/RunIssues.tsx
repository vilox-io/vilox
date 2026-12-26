import { useEffect, useState } from "react";
import { ChevronRight, FileCode, ListChecks } from "lucide-react";
import type { FailureTriage, RunCell, RunDeviceSnapshot } from "../generated/protocol";
import { call } from "../bridge";
import { caseFileName, deviceName, formatDuration, needsRerun, runErrorCode } from "../run-submission";
import { runStatus } from "../studio-state";
import "./RunIssues.css";

export function RunIssues({ cells, devices, onSelect }: {
  cells: RunCell[];
  devices: readonly RunDeviceSnapshot[];
  onSelect: (cell: RunCell) => void;
}) {
  const groups = new Map<string, RunCell[]>();
  for (const cell of cells) {
    if (!needsRerun(cell.status)) continue;
    const code = runErrorCode(cell.reason ?? "");
    const key = JSON.stringify([cell.caseId, cell.status, code, cell.failedStep]);
    const group = groups.get(key) ?? [];
    group.push(cell);
    groups.set(key, group);
  }
  if (!groups.size) return null;
  return (
    <section className="s4-issues" aria-label="待排查">
      <h3><ListChecks size={15} />待排查 · {groups.size} 组</h3>
      <div className="s4-issues-list">
        {Array.from(groups, ([key, group]) => {
          const first = group[0];
          const code = runErrorCode(first.reason ?? "");
          return (
            <div className="s4-issue" key={key}>
              <div>
                <strong>{first.title || caseFileName(first.casePath || first.caseId)}</strong>
                <small>
                  {runStatus(first.status).label}
                  {first.failedStep > 0 && ` · 步骤 ${first.failedStep}`}
                  {/^[A-Z][A-Z0-9_]+$/.test(code) && ` · ${code}`}
                </small>
              </div>
              <div className="s4-issue-devices">
                {group.map(cell => (
                  <button key={cell.deviceId} type="button" onClick={() => onSelect(cell)}>
                    {deviceName(cell.deviceId, devices)}<ChevronRight size={13} />
                  </button>
                ))}
              </div>
            </div>
          );
        })}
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
  const observations = facts.observations;
  const source = facts.source && cell.casePath;
  const comparison = triage.comparison;
  const network = facts.network ?? observations?.network ?? observations?.detailNetwork;
  const detailStep = observations?.detailStep;
  const step = facts.step;
  const differenceStep = comparison?.step;
  const author = facts.authorFailure;
  const input = facts.precedingInput;
  return (
    <section className="s4-failure-facts" aria-label="失败证据">
      <div className="s4-fact-heading">
        <strong>{category[facts.category]}</strong>
        {step && <button type="button" onClick={() => onStep(step)}>步骤 {step} · {facts.action}</button>}
        {source && <button type="button" onClick={() => onSource(source)}><FileCode size={13} />运行时源码</button>}
      </div>
      {author && <div>
        用例异常 · {authorStage[author.stage] ?? author.stage}阶段
        {author.stage !== "body" && author.stage !== "fixture" && ` · 第 ${author.index + 1} 项`}
        {" · "}<code>{author.code}</code>
        {author.messageCode && <>{" · "}<code>{author.messageCode}</code></>}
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
            {item.dimension && " · " + item.dimension} #{item.flowId.slice(-6)}
          </button>
        ))}
      </div>}
      {!observations?.aggregationGap && facts.gaps.includes("NETWORK_DECISIONS_UNAVAILABLE") && <div>归档缺少逐条请求的匹配记录。</div>}
      {facts.gaps.includes("AUTHOR_FAILURE_UNREADABLE") && <div>用例异常记录无法读取。</div>}
      {facts.gaps.includes("FAILED_STEP_UNAVAILABLE") && <div>归档未定位到失败步骤。</div>}
      {comparison && <div className="s4-fact-history">
        {differenceStep && <button type="button" onClick={() => onStep(differenceStep)}>首个差异</button>}
        {comparison.reason}
        {comparison.runId && <small>参照 {comparison.runId} · 第 {comparison.attempt} 次</small>}
      </div>}
      <div>{facts.nextCheck}</div>
    </section>
  );
}
