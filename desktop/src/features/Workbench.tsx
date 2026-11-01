import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type { Device, Run } from "../generated/protocol";
import { useStudio } from "../StudioContext";
import { deviceLabel, deviceState } from "../device-state";
import { Badge, date, Empty } from "../components/ui";
import { DeviceCard } from "./Devices";
import { LiveRun } from "./LiveRun";

export function runnableDevice(device: Device) {
  return (
    !device.fenced &&
    !device.holdId &&
    !device.activeInputId &&
    device.control?.status === "connected" &&
    device.readiness.program?.status === "ready"
  );
}
export function closureLabel(run: Run) {
  if (!run.cleanup?.length) return "尚无资源关闭结果";
  if (run.cleanup.every((resource) => resource.status === "closed"))
    return "资源已关闭";
  return "仍有资源需要确认";
}

/** Reconcile the known original input. This component never resends an action. */
export function InputRecovery({ device }: { device: Device }) {
  const { workspace, online, busy, perform, setNotice } = useStudio();
  const current = useRef(true);
  const [result, setResult] = useState("");
  useEffect(() => {
    current.current = true;
    return () => {
      current.current = false;
    };
  }, []);
  const inputId = device.activeInputId;
  async function reconcile() {
    if (!inputId) return;
    const value = await perform(async () => {
      const answer = await call("input.reconcile", workspace, {
        inputId,
        waitMs: 0,
      });
      if (
        answer.inputId !== inputId ||
        answer.deviceId !== device.deviceId ||
        answer.actionId !== inputId ||
        (device.sessionId && answer.sessionId !== device.sessionId) ||
        !["resolved", "running", "unknown"].includes(answer.status)
      )
        throw new Error("原操作读回身份不一致，设备状态未作确认。");
      return answer;
    });
    if (!value || !current.current) return;
    const message =
      value.status === "resolved"
        ? !value.result || value.result.effect === "unknown"
          ? "原操作已结束，操作效果仍未确认；未重放输入。"
          : value.evidenceFailure === "ACT_EVIDENCE_FAILED"
            ? "原操作效果已确认，但截图或差异证据未保存；请核对更新后的设备状态。"
            : "已取得原操作的确定结果；请核对更新后的设备状态。"
        : value.status === "running"
          ? "原操作仍在执行，继续保留占用。"
          : "原操作结果仍未确认，未重放输入。";
    setResult(message);
    setNotice(message);
  }
  return (
    <section className="workbench-recovery" aria-label="原操作恢复诊断">
      <p>
        连接：{device.control?.status === "connected" ? "已连接" : "仍需确认"} ·
        输入：
        {device.activeInputId
          ? "存在待核对操作"
          : device.fenced
            ? "后续输入已暂停"
            : "未报告待核对操作"}
      </p>
      <p className="muted">
        读取原操作状态不会重放输入，也不以画面更新代替操作结束。
      </p>
      {inputId && (
        <button
          type="button"
          disabled={!online || busy}
          onClick={() => void reconcile()}
        >
          读取原操作状态
        </button>
      )}
      {result && <p role="status">{result}</p>}
    </section>
  );
}

export function Workbench() {
  const studio = useStudio();
  const {
    workspace,
    devices,
    preparations,
    manualHolds,
    versions,
    drafts,
    runs,
    selectedRun,
    online,
    busy,
    workbenchDefinition,
    workbenchDevices,
    setWorkbenchDefinition,
    setWorkbenchDevices,
    setPage,
    setDialog,
    setSelectedRun,
    setReport,
    setAttention,
    perform,
    openReport,
    openDraft,
    runActivity,
  } = studio;
  const frozen = versions.filter(
    (version) => !version.draft && version.workspaceId === workspace,
  );
  const definition = frozen.find(
    (version) => version.definitionHash === workbenchDefinition,
  );
  const chosen = devices.filter((device) =>
    workbenchDevices.includes(device.deviceId),
  );
  const canRun =
    !!definition &&
    workbenchDevices.length > 0 &&
    chosen.length === workbenchDevices.length &&
    chosen.every(runnableDevice);
  const activeRuns = runs.filter(
    (run) => run.workspaceId === workspace && !run.sealedAt,
  );
  const selected =
    selectedRun?.workspaceId === workspace
      ? (runs.find((run) => run.runId === selectedRun.runId) ?? selectedRun)
      : null;
  const task =
    selected ??
    activeRuns[0] ??
    runs.find((run) => run.workspaceId === workspace) ??
    null;
  const taskChoices = task
    ? [task, ...activeRuns.filter((run) => run.runId !== task.runId)]
    : activeRuns;
  const attention = devices.filter(
    (device) =>
      device.fenced ||
      device.activeInputId ||
      device.control?.status === "needs_attention",
  );
  const preview = chosen[0];
  async function start() {
    if (!online || busy || !canRun || !definition) return;
    const run = await perform(async () => {
      const value = await call("run.start", workspace, {
        definitionHash: definition.definitionHash,
        deviceIds: workbenchDevices,
        kind: "regression",
        allowFlaky: false,
        networkSessions: {},
      });
      if (value.workspaceId !== workspace || !value.runId)
        throw new Error("运行身份与当前工作区不一致。");
      return value;
    });
    if (run) {
      setSelectedRun(run);
      setReport(null);
    }
  }
  return (
    <div className="workbench" aria-label="任务工作台">
      <p className="page-description">
        选一个冻结用例和本次设备，从操作到检查，再回到可核对的结果。
      </p>
      {attention.length > 0 && (
        <section className="workbench-attention" aria-label="待处理设备">
          <div>
            <strong>先处理尚未确认的设备</strong>
            <p>已有输入或连接仍需核对；其他可用设备可以独立运行。</p>
          </div>
          <div className="actions">
            {attention.map((device) => (
              <button
                key={device.deviceId}
                onClick={() => setAttention(device)}
              >
                {deviceLabel(device)} · 查看处理要求
              </button>
            ))}
          </div>
        </section>
      )}
      <div className="workbench-columns">
        <section
          className="panel workbench-launch"
          aria-labelledby="workbench-launch-title"
        >
          <div className="panel-heading">
            <div>
              <p className="eyebrow">下一次任务</p>
              <h2 id="workbench-launch-title">从一个明确目标开始</h2>
            </div>
            <span className="workbench-step">01 — 03</span>
          </div>
          <label className="workbench-field">
            <span>01 · 选择已冻结用例</span>
            <select
              aria-label="工作台用例"
              value={workbenchDefinition}
              disabled={!online || busy}
              onChange={(event) => setWorkbenchDefinition(event.target.value)}
            >
              <option value="">选择要验证的版本</option>
              {frozen.map((version) => (
                <option
                  key={version.caseId + ":" + version.version}
                  value={version.definitionHash}
                >
                  {version.title} · v{version.version}
                </option>
              ))}
            </select>
          </label>
          {definition && (
            <div className="workbench-definition">
              <strong>{definition.title}</strong>
              <span>
                v{definition.version} · 冻结于 {date(definition.frozenAt)}
              </span>
            </div>
          )}
          {!frozen.length && (
            <p className="muted">
              先在用例页完成检查并冻结版本，再启动回归任务。
            </p>
          )}
          <fieldset className="workbench-device-choices">
            <legend>02 · 选择本次设备</legend>
            {devices.map((device) => {
              const selected = workbenchDevices.includes(device.deviceId);
              const state = deviceState(
                device,
                preparations.find(
                  (item) => item.preparationId === device.preparationId,
                ),
              );
              return (
                <label
                  key={device.deviceId}
                  className={
                    "workbench-device-choice" + (selected ? " is-selected" : "")
                  }
                >
                  <input
                    type="checkbox"
                    checked={selected}
                    disabled={
                      !online || busy || (!selected && !runnableDevice(device))
                    }
                    onChange={(event) =>
                      setWorkbenchDevices((before) =>
                        event.target.checked
                          ? [
                              ...before.filter((id) => id !== device.deviceId),
                              device.deviceId,
                            ]
                          : before.filter((id) => id !== device.deviceId),
                      )
                    }
                  />
                  <span>
                    <strong>{deviceLabel(device)}</strong>
                    <small>
                      {device.platform} ·{" "}
                      {device.holdId || device.activeInputId
                        ? "已有任务或控制占用"
                        : state.label}
                    </small>
                  </span>
                  <Badge state={state.badge}>{state.label}</Badge>
                </label>
              );
            })}
            {!devices.length && (
              <p className="muted">
                {online
                  ? "还没有可选择的设备。"
                  : "连接恢复后重新读取设备状态。"}
              </p>
            )}
          </fieldset>
          <div className="workbench-launch-actions">
            <button
              className="primary"
              disabled={!online || busy || !canRun}
              onClick={() => void start()}
            >
              {busy ? "正在处理…" : "03 · 开始运行"}
            </button>
            <button onClick={() => setPage("cases")}>编辑用例</button>
            <button disabled={!online} onClick={() => setPage("devices")}>
              接入与准备设备
            </button>
          </div>
          <p className="muted">
            仅运行所选版本与设备。手工网络会话保持原有归属；需要借用时请使用“新建运行”。
          </p>
          {(studio.history.versions?.nextCursor ||
            studio.history.drafts?.nextCursor) && (
            <button className="subtle" onClick={() => setPage("cases")}>
              前往用例页加载更多版本 →
            </button>
          )}
        </section>
        <aside className="panel workbench-library" aria-label="用例与探索入口">
          <p className="eyebrow">把目标变成可重复的检查</p>
          <h2>用例与探索</h2>
          <p className="muted">
            已有流程继续编辑；新目标先探索，再补充检查和冻结版本。
          </p>
          {drafts.slice(0, 3).map((draft) => (
            <button
              className="workbench-draft"
              key={draft.caseId}
              disabled={!online}
              onClick={() =>
                openDraft(workspace, {
                  caseId: draft.caseId,
                  revision: draft.revision,
                })
              }
            >
              <span>{draft.title}</span>
              <small>草稿 · r{draft.revision} →</small>
            </button>
          ))}
          <div className="actions">
            <button onClick={() => setPage("cases")}>查看用例</button>
            <button
              disabled={!online}
              onClick={() => {
                studio.setExploreDevices([]);
                setDialog("explore");
              }}
            >
              从目标探索
            </button>
          </div>
          <p className="muted">
            探索会留下草稿和发现；检查结果由实际运行记录。
          </p>
        </aside>
      </div>
      <section
        className="workbench-current"
        aria-labelledby="workbench-task-title"
      >
        <div className="panel-heading">
          <h2 id="workbench-task-title">当前任务</h2>
          <button className="subtle" onClick={() => setPage("runs")}>
            全部运行 →
          </button>
        </div>
        {task ? (
          <>
            <div className="workbench-task-summary panel">
              <div>
                <strong>
                  {versions.find(
                    (version) => version.definitionHash === task.definitionHash,
                  )?.title ??
                    (task.kind === "exploration" ? "自然语言探索" : "运行任务")}
                </strong>
                <small>
                  {task.runId} · {date(task.createdAt)}
                </small>
              </div>
              <dl>
                <div>
                  <dt>任务进度</dt>
                  <dd>
                    <Badge
                      state={
                        !online && !task.sealedAt ? "unknown" : task.lifecycle
                      }
                    >
                      {!online && !task.sealedAt ? "连接恢复后核对" : undefined}
                    </Badge>
                  </dd>
                </div>
                <div>
                  <dt>执行结果</dt>
                  <dd>
                    <Badge state={task.verdict?.headline ?? "undetermined"}>
                      {task.verdict ? undefined : "尚无结论"}
                    </Badge>
                  </dd>
                </div>
                <div>
                  <dt>资源关闭</dt>
                  <dd>{closureLabel(task)}</dd>
                </div>
              </dl>
              {task.sealedAt && (
                <button onClick={() => void openReport(task.runId)}>
                  打开证据报告
                </button>
              )}
            </div>
            {taskChoices.length > 1 && (
              <label className="workbench-field">
                查看其他任务
                <select
                  aria-label="当前任务"
                  value={task.runId}
                  onChange={(event) =>
                    setSelectedRun(
                      taskChoices.find(
                        (run) => run.runId === event.target.value,
                      ) ?? null,
                    )
                  }
                >
                  {taskChoices.map((run) => (
                    <option key={run.runId} value={run.runId}>
                      {run.runId}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {!task.sealedAt && (
              <LiveRun
                key={workspace + ":" + task.runId}
                run={task}
                activityRevision={runActivity[task.runId]}
                devices={devices}
                workspace={workspace}
                online={online}
                perform={perform}
                openReport={(id) => void openReport(id)}
              />
            )}
          </>
        ) : (
          <Empty
            title="还没有运行任务"
            detail="选择上方冻结用例和设备后，本次执行、检查与证据会在这里展开。"
          />
        )}
      </section>
      {preview && (
        <details className="workbench-device-panel">
          <summary>设备画面与控制 · {deviceLabel(preview)}</summary>
          <p className="muted">
            查看与手工控制使用设备当前的真实连接；手工控制占用结束后才能交给回归任务。
          </p>
          <DeviceCard
            key={workspace + ":" + preview.deviceId}
            device={preview}
            preparation={preparations.find(
              (item) => item.preparationId === preview.preparationId,
            )}
            manualHold={manualHolds.find(
              (hold) =>
                hold.workspaceId === workspace &&
                hold.deviceId === preview.deviceId &&
                hold.holdId === preview.holdId,
            )}
            workspace={workspace}
            online={online}
            perform={perform}
            attention={() => setAttention(preview)}
            onDraft={openDraft}
          />
        </details>
      )}
    </div>
  );
}
