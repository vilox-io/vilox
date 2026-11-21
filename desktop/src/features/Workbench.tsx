import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type { AppSDKReconciliation, Device, InputReconciliation, NativeInput, Run } from "../generated/protocol";
import { useStudio } from "../StudioContext";
import { deviceLabel, deviceRecoveryPlan, deviceState } from "../device-state";
import { Badge, date, Empty } from "../components/ui";
import { DeviceCard } from "./Devices";
import { LiveRun } from "./LiveRun";
import { useRunSubmission } from "../run-submission";
import { CoverageTargetChoices, type RunCoverageTarget } from "./Forms";
import { publicInputReceipt } from "./ManualInputReceipt";
import { TaskErrorActions } from "./TaskErrorActions";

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

/** Inspect the exact original and use its own receipt protocol without replay. */
export function InputRecovery({ device }: { device: Device }) {
  const { workspace, online, busy, perform, setNotice } = useStudio();
  const current = useRef(true);
  const request = useRef(0);
  const [originalId, setOriginalId] = useState<string>();
  const [input, setInput] = useState<NativeInput | null>(null);
  const [proof, setProof] = useState<InputReconciliation | null>(null);
  const [sdkProof, setSDKProof] = useState<AppSDKReconciliation | null>(null);
  const [result, setResult] = useState("");
  // Keep the inspected identity when its old session or active lane changes.
  const inputId = originalId ?? device.activeInputId;
  const latest = useRef({ workspace, device, inputId });
  latest.current = { workspace, device, inputId };
  useEffect(() => {
    current.current = true;
    return () => {
      current.current = false;
    };
  }, []);

  function isCurrent(revision: number, id: string) {
    return current.current && request.current === revision &&
      latest.current.workspace === workspace &&
      latest.current.device.deviceId === device.deviceId &&
      latest.current.inputId === id;
  }
  function sameGeneration(value: Device, original: NativeInput) {
    return value.deviceId === original.deviceId &&
      value.sessionId === original.sessionId &&
      value.holdId === original.holdId && value.epoch === original.epoch &&
      (!value.activeInputId || value.activeInputId === original.inputId);
  }
  const nativeAct = input?.certaintyMode === "native_rpc" && input.operation === "act";
  const pendingAct = nativeAct && input.studioState === "dispatching" &&
    (input.settlement === "running" || input.settlement === "interrupted");
  const canReconcile = pendingAct && sameGeneration(device, input);

  async function inspect() {
    if (!inputId || !workspace) return;
    const revision = ++request.current;
    setOriginalId(inputId);
    setResult("");
    setProof(null);
    setSDKProof(null);
    const value = await perform(async () => {
      const answer = await call("input.get", workspace, { inputId });
      if (answer.inputId !== inputId || answer.deviceId !== device.deviceId)
        throw new Error("原输入身份与所选设备不一致，未显示该记录。");
      return answer;
    });
    if (value && isCurrent(revision, inputId)) setInput(value);
  }
  async function reconcile() {
    if (!input || !canReconcile || !workspace) return;
    const original = input;
    const revision = ++request.current;
    setResult("");
    setProof(null);
    const value = await perform(async () => {
      const answer = await call("input.reconcile", workspace, {
        inputId: original.inputId,
        waitMs: 0,
      });
      if (
        answer.inputId !== original.inputId ||
        answer.deviceId !== original.deviceId ||
        answer.actionId !== original.inputId ||
        answer.sessionId !== original.sessionId ||
        (answer.result && (answer.result.actionId !== original.inputId ||
          answer.result.sessionId !== original.sessionId))
      )
        throw new Error("原操作读回身份不一致，设备状态未作确认。");
      return answer;
    });
    if (!value || !isCurrent(revision, original.inputId)) return;
    const message =
      value.status === "resolved"
        ? !value.result || value.result.effect === "unknown"
          ? "原操作效果仍未确认；未重放输入。"
          : value.evidenceFailure === "ACT_EVIDENCE_FAILED"
            ? "原操作效果已确认，但截图或差异证据未保存；请核对更新后的设备状态。"
            : "已取得原操作的确定结果；请核对更新后的设备状态。"
        : value.status === "running"
          ? "原生执行器报告原操作仍在执行。"
          : "原操作结果仍未确认，未重放输入。";
    setResult(message);
    setProof(value);
    setNotice(message);
  }
  async function reconcileSDK() {
    if (!input || input.certaintyMode !== "app_sdk" || input.settlement !== "interrupted" || !workspace) return;
    const original = input;
    const revision = ++request.current;
    setResult("");
    setSDKProof(null);
    const value = await perform(async () => {
      const answer = await call("device.app.sdk.reconcile", workspace, { inputId: original.inputId });
      if (answer.input.inputId !== original.inputId || answer.input.deviceId !== original.deviceId ||
        answer.input.sessionId !== original.sessionId || answer.input.payloadHash !== original.payloadHash)
        throw new Error("SDK 原回执身份不一致，设备状态未作确认。");
      return answer;
    });
    if (!value || !isCurrent(revision, original.inputId)) return;
    setSDKProof(value);
    const message = value.status === "resolved"
      ? `已取得原 SDK 操作的结束回执${value.errorCode ? `（${value.errorCode}）` : ""}；原未知记录保留，未重放调用。`
      : "没有可确认的原 SDK 结束回执；未知结果和输入限制继续保留，未重放调用。";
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
        读取已保存的原输入不会重放操作；设备在线或画面更新不代表原操作已结束。
      </p>
      {inputId && <p>原输入：<code>{inputId}</code> · {device.activeInputId === inputId
        ? "当前待核对操作" : "历史记录"}</p>}
      {!workspace && <p className="muted">选择原操作所属项目后才能查看记录。</p>}
      {inputId && (
        <button
          type="button"
          disabled={!online || busy || !workspace}
          onClick={() => void inspect()}
        >
          {input ? "刷新原输入记录" : "查看原输入记录"}
        </button>
      )}
      {device.activeInputId && device.activeInputId !== inputId && <button
        type="button" disabled={busy}
        onClick={() => {
          ++request.current;
          setOriginalId(device.activeInputId);
          setInput(null);
          setProof(null);
          setSDKProof(null);
          setResult("");
        }}
      >查看当前待核对操作</button>}
      {input && <>
        <p>操作：<code>{input.operation}</code> · 确认模式：<code>{input.certaintyMode ?? "未声明"}</code> · 原结算：<code>{input.settlement}</code></p>
        <p>原会话：<code>{input.sessionId}</code></p>
        {input.certaintyMode === "app_sdk" ? <p className="muted">
          仅查询原扩展保存的回执，不重新连接 App 或执行工具。没有确定回执时继续保留未知结果。
        </p> : !nativeAct ? <p className="muted">
          请在原平台或工具操作的所属流程中核对实际回执与结束状态；此处仅查看已保存记录。
        </p> : !pendingAct ? <p className="muted">
          该原生 Act 当前不需要执行中或中断状态核对；以上保留原结算记录。
        </p> : !canReconcile && <p className="muted">
          原输入与设备当前会话或占用不一致；可查看历史，不能通过当前会话核对该操作。
        </p>}
        {canReconcile && <button type="button" disabled={!online || busy || !workspace}
          onClick={() => void reconcile()}>核对原生 Act 结果</button>}
        {input.certaintyMode === "app_sdk" && input.settlement === "interrupted" &&
          input.studioState === "dispatching" && <button type="button" disabled={!online || busy || !workspace}
            onClick={() => void reconcileSDK()}>查询原 SDK 结束回执</button>}
        <details><summary>原输入诊断元数据</summary>
          <pre>{JSON.stringify({ ...publicInputReceipt(input), attemptId: input.attemptId, epoch: input.epoch }, null, 2)}</pre>
        </details>
      </>}
      {proof && <details><summary>原生 Act 核对回执</summary>
        <pre>{JSON.stringify(proof, null, 2)}</pre>
      </details>}
      {sdkProof && <details><summary>SDK 原回执核对结果</summary>
        <pre>{JSON.stringify({ ...sdkProof, input: publicInputReceipt(sdkProof.input) }, null, 2)}</pre>
      </details>}
      {result && <p role="status">{result}</p>}
    </section>
  );
}

function TaskEntry() {
  const studio = useStudio();
  const { workspace, workspaces, devices, selectedDeviceId, setSelectedDeviceId, online, busy, setPage, setDialog } = studio;
  const device = devices.find(item => item.deviceId === selectedDeviceId);
  const project = workspaces.find(item => item.workspaceId === workspace);
  const appId = device && project?.apps[device.platform];
  return <section className="panel task-entry" aria-label="选择任务入口">
    <div className="panel-heading"><div><p className="eyebrow">当前目标</p><h2>这次要解决什么问题？</h2></div>
      <span className="muted">{project?.name ?? "尚未选择项目"}</span></div>
    <label className="workbench-field">设备与 App
      <select aria-label="任务目标设备" value={selectedDeviceId} disabled={!online || busy} onChange={event => setSelectedDeviceId(event.target.value)}>
        <option value="">选择设备；独立网络可以不选</option>
        {devices.map(item => <option key={item.deviceId} value={item.deviceId}>{deviceLabel(item)} · {item.platform}</option>)}
        {selectedDeviceId && !device && <option value={selectedDeviceId}>原设备暂不在当前清单中</option>}
      </select>
    </label>
    {!online && <p role="status">尚未确认执行引擎连接；设备列表可能是上次读取的状态，执行不可用。<a href="#/settings?tab=engine">检查引擎设置</a>，连接恢复后从原任务读回状态。</p>}
    {online && !devices.length && <p role="status">当前没有已发现的设备。<a href="#/devices">接入与准备设备</a>；固定覆盖任务仍可先创建并等待分配。</p>}
    <p className="muted">智能生成与探索需要对应模型用途，固定用例无需模型。<a href="#/settings?tab=models">模型设置</a> · <a href="#/settings?tab=permissions">权限设置</a> · <a href="#/plugins">查看扩展</a>（普通 App 测试无需业务扩展）。</p>
    {device && <p className="muted">{appId ? `项目 App：${appId}` : "项目尚未声明此平台 App；可在设备 App 管理中检查、安装或启动。"}</p>}
    <div className="task-entry-options">
      <article><h3>手工联调与复现</h3><p>打开设备与 App，检查、操作或录制；有复用价值时再保存用例。</p>
        <button disabled={!online} onClick={() => setPage("devices")}>{device ? "打开所选设备与 App" : "选择或接入设备"}</button>
        {workspace && device && <button disabled={!online} onClick={() => setPage("record")}>录制复现用例</button>}
      </article>
      <article><h3>执行自动测试</h3><p>从冻结用例运行，或从目标探索并留下草稿；执行与证据由同一引擎记录。</p>
        <button disabled={!online || !workspace} onClick={() => setDialog("run")}>选择用例与设备</button>
        <button disabled={!online || !workspace} onClick={() => { studio.setExploreDevices(device ? [device.deviceId] : []); setDialog("explore"); }}>从目标探索</button>
      </article>
      <article><h3>独立抓包与 Mock</h3><p>直接建立网络会话、查看请求、编辑 Mock，无需创建测试用例。</p>
        <button disabled={!online || !workspace} onClick={() => setPage("network")}>打开网络工作区</button>
        {!workspace && <p className="muted">先选择项目以保存流量与 Mock；不要求用例或源码。</p>}
      </article>
    </div>
    {!workspace && <div className="actions"><button disabled={!online} className="primary" onClick={() => setDialog("workspace")}>创建项目工作区</button><span className="muted">设备与 App 管理可以直接使用。</span></div>}
  </section>;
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
  const submission = useRunSubmission(workspace, perform, run => { setSelectedRun(run); setReport(null); });
  const [coverageTargets, setCoverageTargets] = useState<RunCoverageTarget[]>([]);
  useEffect(() => { setCoverageTargets([]); }, [workspace]);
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
    coverageTargets.length > 0;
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
  const attention = devices.filter(device => deviceRecoveryPlan(
    device,
    preparations.find(item => item.preparationId === device.preparationId),
    manualHolds.find(item => item.holdId === device.holdId),
  ).blockers.length > 0);
  const preview = devices.find(device => device.deviceId === studio.selectedDeviceId) ?? chosen[0];
  async function start() {
    if (!online || busy || !canRun || !definition) return;
    if (workbenchDevices.some(deviceId => !!studio.workbenchNetworkSessions[deviceId])) {
      setDialog("run");
      return;
    }
    await submission.submit({ definitionHash: definition.definitionHash, coverageTargets, deviceIds: workbenchDevices,
      kind: "regression", allowFlaky: false, networkSessions: {} });
  }
  if (!workspace) return <div className="workbench"><TaskEntry /></div>;
  return (
    <div className="workbench" aria-label="任务工作台">
      <p className="page-description">
        从问题、用例或设备开始；手工联调、自动执行和网络共用当前项目与事实。
      </p>
      <TaskEntry />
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
                onClick={() => setAttention({ device, unknownInput: false })}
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
            <span className="workbench-step">01 — 04</span>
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
          <CoverageTargetChoices targets={coverageTargets} onChange={setCoverageTargets} devices={devices}
            candidateIds={workbenchDevices} disabled={!online || busy || submission.busy} legend="02 · 明确覆盖目标" />
          <fieldset className="workbench-device-choices">
            <legend>03 · 选择候选设备池</legend>
            <p className="muted">同类设备是候选关系，不会因候选数量增加覆盖分母。</p>
            {!workbenchDevices.length && <p role="status">候选池为空，可先创建任务并等待后续分配。</p>}
            {devices.map((device) => {
              const selected = workbenchDevices.includes(device.deviceId);
              const state = deviceState(device);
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
                      !online || busy || submission.busy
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
                      {device.platform} · {device.kind === "unknown" ? "类别待确认" : device.kind === "physical" ? "真机" : "模拟器"} ·{" "}
                      {device.holdId || device.activeInputId
                        ? "已有任务或控制占用"
                        : state.label}
                    </small>
                  </span>
                  <Badge state={state.badge}>{state.label}</Badge>
                </label>
              );
            })}
            {workbenchDevices.filter(id => !devices.some(device => device.deviceId === id)).map(id => <label className="workbench-device-choice is-selected" key={id}>
              <input type="checkbox" checked disabled={!online || busy || submission.busy}
                onChange={() => setWorkbenchDevices(before => before.filter(value => value !== id))} />
              <span><strong>{deviceLabel(undefined, id)}</strong><small>未出现在当前设备清单中；保留候选或明确取消。</small></span>
            </label>)}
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
              disabled={!online || busy || submission.blocked || !canRun}
              onClick={() => void start()}
            >
              {busy ? "正在处理…" : workbenchDevices.some(deviceId => !!studio.workbenchNetworkSessions[deviceId]) ? "打开运行表单并确认覆盖与网络" : !workbenchDevices.length ? "04 · 创建任务并等待分配" : "04 · 开始运行"}
            </button>
            <button onClick={() => setPage("cases")}>编辑用例</button>
            <button disabled={!online} onClick={() => setPage("devices")}>
              接入与准备设备
            </button>
          </div>
          {submission.pending && <p role="status">原运行提交尚未确认。<button disabled={!online || submission.busy} onClick={() => void submission.readback()}>读回原运行提交</button></p>}
          {submission.error && <><p role="alert">{submission.error}</p><TaskErrorActions error={submission.error} code={submission.errorCode} /></>}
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
                studio.setExploreDevices(studio.selectedDeviceId ? [studio.selectedDeviceId] : []);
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
          <button className="subtle" disabled={!online} onClick={() => setPage("agents")}>查看代理活动</button>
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
                sessions={studio.sessions}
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
            attention={unknownInput => setAttention({ device: preview, unknownInput: unknownInput ?? false })}
            onDraft={openDraft}
          />
        </details>
      )}
    </div>
  );
}
