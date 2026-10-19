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
  NativeInput,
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
import { cacheEvidence, cachedEvidence, type Report } from "../cache";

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
  if (input.settlement.startsWith("unknown")) return "? 操作未确认";
  if (input.settlement === "settled_ok") return "已结算成功";
  if (input.settlement === "settled_error") return "已结算失败";
  if (input.settlement === "rejected_before_effect") return "生效前拒绝";
  return "未发送";
}
function ReportNativeTimeline({ report, inputs }: { report: Report; inputs: NativeInput[] }) {
  const deviceName = (id: string) =>
    report.devices?.find((device) => device.deviceId === id)?.alias ?? id;
  const attemptName = (id: string) => {
    const attempt = report.attempts.find((item) => item.attemptId === id);
    return attempt ? `第 ${attempt.index + 1} 次尝试 · ${attempt.testId}` : id;
  };
  return (
    <section className="panel">
      <h2>运行原生时间线</h2>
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
              <p className="muted">回执依据：{input.receipt?.terminalBasis ?? "未记录终止依据"} · {input.receipt?.source ?? "无原生回执"}</p>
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
                  reconciliations: input.reconciliations,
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
            const reset = inputs.find((input) => input.inputId === link.resetInputId);
            return (
              <div className="check-card" key={link.attemptId} data-retry-attempt={link.attemptId}>
                <strong>{deviceName(link.deviceId)} · {link.testId}</strong>
                <p>{attemptName(link.previousAttemptId)} → 重置 <span className="mono">{link.resetInputId}</span> → {attemptName(link.attemptId)}</p>
                <p className={reset?.settlement === "settled_ok" ? "muted" : "warning-text"}>
                  {reset ? inputResult(reset) : "关联的重置记录不可用"} · 回执依据：{reset?.receipt?.terminalBasis ?? "未记录终止依据"}
                </p>
                <details><summary>重试关联详情</summary><pre>{json(link)}</pre></details>
              </div>
            );
          })}
        </>
      )}
    </section>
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
export function ReportView({
  report,
  online,
  workspace,
  perform,
  back,
}: {
  report: Report;
  online: boolean;
  workspace: string;
  perform: Perform;
  back: () => void;
}) {
  useEffect(() => {
    if (!online) return;
    let lease = "";
    let disposed = false;
    let timer: ReturnType<typeof setInterval> | undefined;
    void call<{ leaseId: string }>("report.open", workspace, {
      runId: report.run.runId,
    })
      .then((result) => {
        lease = result.leaseId;
        if (disposed) {
          void call("report.close", workspace, { leaseId: lease }).catch(
            () => {},
          );
          return;
        }
        timer = setInterval(
          () =>
            void call("report.renew", workspace, { leaseId: lease }).catch(
              () => {},
            ),
          30000,
        );
      })
      .catch(() => {});
    return () => {
      disposed = true;
      clearInterval(timer);
      if (lease)
        void call("report.close", workspace, { leaseId: lease }).catch(
          () => {},
        );
    };
  }, [online, workspace, report.run.runId]);
  const [selected, setSelected] = useState<Attempt>(report.attempts[0]);
  const [evidence, setEvidence] = useState<{
    item: EvidenceItem;
    base64: string;
  } | null>(null);
  const [unavailable, setUnavailable] = useState("");
  const [review, setReview] = useState("");
  const nativeInputs = reportNativeInputs(report);
  async function openEvidence(id: string) {
    setUnavailable("");
    try {
      const value = online
        ? await call<{ item: EvidenceItem; base64: string }>(
            "evidence.read",
            workspace,
            { evidenceId: id, raw: false },
          )
        : await cachedEvidence(id);
      if (online) await cacheEvidence(value);
      setEvidence(value);
    } catch (e) {
      setEvidence(null);
      setUnavailable(e instanceof Error ? e.message : "证据未保存");
    }
  }
  return (
    <>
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
            disabled={!online}
            onClick={() =>
              void perform(
                () =>
                  call("report.export", workspace, {
                    runId: report.run.runId,
                    profile: "share",
                  }),
                "离线报告包已生成。",
              )
            }
          >
            导出脱敏报告
          </button>
        </div>
      </div>
      <p className="muted">
        封存于 {date(report.sealedAt)} ·{" "}
        {online ? "已校验清单" : "本机保存的封存版本，仅只读"} · {report.notice}
      </p>
      <ReportNativeTimeline report={report} inputs={nativeInputs} />
      {report.matrix && report.devices && (
        <div className="panel table-scroll">
          <table>
            <thead>
              <tr>
                <th>用例 × 设备</th>
                {report.devices.map((device) => (
                  <th key={device.deviceId}>
                    {device.alias ?? device.model ?? device.deviceId}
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
                          {notApplicable ? <span title="不计入这台设备的必测项"><Badge state="skip">平台不适用</Badge></span> : <Badge state={row?.verdict?.headline ?? "incomplete"} />}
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
              setSelected(a);
              setEvidence(null);
            }}
          >
            <Badge state={a.verdict?.headline ?? "undetermined"} />
            {report.devices?.find((device) => device.deviceId === a.deviceId)
              ?.alias ?? a.deviceId.slice(-8)}{" "}
            · 第 {a.index + 1} 次
          </button>
        ))}
      </div>
      {selected ? (
        <>
          <div className="dimension-row">
            <Badge
              state={selected.lifecycle === "completed" ? "pass" : "incomplete"}
            >
              生命周期：{names[selected.lifecycle] ?? selected.lifecycle}
            </Badge>
            <Badge
              state={
                selected.checks.some((c) => c.required && c.status !== "pass")
                  ? "undetermined"
                  : "pass"
              }
            >
              检查项：
              {selected.checks.filter((c) => c.status === "pass").length}/
              {selected.checks.length}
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
                      disabled={!online || !c.evidenceRefs?.length}
                      onClick={() =>
                        void perform(async () => {
                          const result = await call<{
                            publicExplanation: string;
                          }>("model.review", workspace, {
                            attemptId: selected.attemptId,
                            obligationId: c.obligationId,
                            evidenceRefs: c.evidenceRefs,
                          });
                          setReview(result.publicExplanation);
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
              {unavailable && (
                <p className="warning-text">
                  {unavailable}。缺失对象不会被补造。
                </p>
              )}
              {evidence ? (
                <>
                  <p>
                    <Badge state="pass">{evidence.item.mask}</Badge>{" "}
                    {evidence.item.kind}
                  </p>
                  {evidence.item.kind === "screenshot" ? (
                    <img
                      src={"data:image/png;base64," + evidence.base64}
                      alt="封存的检查证据截图"
                    />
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
