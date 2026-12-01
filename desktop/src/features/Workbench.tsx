import { useEffect, useState } from "react";
import { useStudio } from "../StudioContext";
import { deviceLabel, deviceState } from "../device-state";
import { Badge, date, Empty } from "../components/ui";
import { DeviceCard } from "./Devices";
import { LiveRun } from "./LiveRun";
import { useRunSubmission } from "../run-submission";
import { CoverageTargetChoices, type RunCoverageTarget } from "./Forms";
import { TaskErrorActions } from "./TaskErrorActions";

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
      </select>
    </label>
    {!online && <p role="status">执行引擎未连接；设备与运行状态不可用。<a href="#/settings?tab=engine">检查引擎设置</a>。</p>}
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
  const preview = devices.find(device => device.deviceId === studio.selectedDeviceId) ?? chosen[0];
  async function start() {
    if (!online || busy || !canRun || !definition) return;
    if (workbenchDevices.some(deviceId => !!studio.workbenchNetworkSessions[deviceId])) {
      setDialog("run");
      return;
    }
    await submission.submit({ definitionHash: definition.definitionHash, coverageTargets, deviceIds: chosen.map(device => device.deviceId),
      kind: "regression", allowFlaky: false, networkSessions: {} });
  }
  if (!workspace) return <div className="workbench"><TaskEntry /></div>;
  return (
    <div className="workbench" aria-label="任务工作台">
      <p className="page-description">
        从问题、用例或设备开始；手工联调、自动执行和网络共用当前项目与事实。
      </p>
      <TaskEntry />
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
            {!devices.length && (
              <p className="muted">
                {online
                  ? "还没有可选择的设备。"
                  : "执行引擎未连接。"}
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
                    <Badge state={task.lifecycle} />
                  </dd>
                </div>
                <div>
                  <dt>执行结果</dt>
                  <dd>
                    <Badge state={task.verdict?.headline ?? task.lifecycle}>
                      {task.verdict ? undefined : "尚无结论"}
                    </Badge>
                  </dd>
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
            onDraft={openDraft}
          />
        </details>
      )}
    </div>
  );
}
