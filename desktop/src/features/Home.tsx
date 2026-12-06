import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowRight,
  CircleAlert,
  Plus,
  Sparkles,
  Smartphone,
} from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import {
  caseNameFromPath,
  isToday,
  relativeTime,
  runPassRate,
  runStatus,
  taskMissingBasis,
  taskNeedsConfirm,
  type TaskView,
} from "../studio-state";
import {
  Badge,
  Button,
  EmptyState,
  PageHeader,
  StatusDot,
} from "../ui";
import { RunLauncher } from "./RunLauncher";
import "../styles/home.css";

function devicePlatformLabel(platform: string) {
  if (platform === "android") return "Android";
  if (platform === "ios") return "iOS";
  return "HarmonyOS";
}

function deviceStateMeta(device: { state: string }) {
  if (device.state === "running") return { tone: "info" as const, label: "运行中" };
  if (device.state === "needsPrepare") return { tone: "warn" as const, label: "需要准备" };
  if (device.state === "error") return { tone: "err" as const, label: "出错" };
  return { tone: "ok" as const, label: "空闲" };
}

function taskInput(text: string) {
  const value = text.trim();
  if (/^https?:\/\//i.test(value)) {
    if (/gitlab|merge_requests|\/mr\//i.test(value)) return { mr: value };
    return { issue: value };
  }
  return { text: value };
}

function uniqueCases(task: TaskView) {
  return [...new Set(task.points.flatMap(point => point.cases))];
}

function uniqueMocks(task: TaskView) {
  return [...new Set(task.points.flatMap(point => point.mocks))];
}

export function Home() {
  const studio = useStudio();
  const { online, workspace, devices, runs } = studio;
  const [text, setText] = useState("");
  const [planning, setPlanning] = useState(false);
  const [starting, setStarting] = useState(false);
  const [tasks, setTasks] = useState<TaskView[]>([]);
  const [task, setTask] = useState<TaskView>();
  const [taskError, setTaskError] = useState("");
  const [launcherOpen, setLauncherOpen] = useState(false);
  const composer = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    setTask(undefined);
    setTasks([]);
    setText("");
    setTaskError("");
    if (!online || !workspace) return;
    let active = true;
    void call("task.list", workspace, {}).then(values => {
      if (active) setTasks(values as unknown as TaskView[]);
    }).catch(reason => {
      if (active) setTaskError(reason instanceof Error ? reason.message : String(reason));
    });
    return () => { active = false; };
  }, [online, workspace]);

  const activeTasks = useMemo(() => {
    const rank = (status: string) => status === "running" ? 0 : status === "planned" ? 1 : 2;
    return [...tasks].sort((left, right) => rank(left.status) - rank(right.status)).slice(0, 5);
  }, [tasks]);
  const onlineDevices = devices.filter(device => device.state !== "error");
  const running = runs.filter(run => run.status === "running" || run.status === "queued").length;
  const today = runs.filter(run => isToday(run.createdAt)).length;
  const passRate = runPassRate(runs);
  const planCases = task ? uniqueCases(task) : [];
  const planMocks = task ? uniqueMocks(task) : [];
  const newCases = task ? planCases.filter(path => task.points.some(point => point.new && point.cases.includes(path))) : [];
  const needsConfirm = task ? taskNeedsConfirm(task) : false;

  async function plan() {
    if (!text.trim() || !workspace) return;
    setPlanning(true);
    setTaskError("");
    setTask(undefined);
    try {
      const value = await call("task.plan", workspace, taskInput(text)) as unknown as TaskView;
      setTask(value);
      setTasks(current => [value, ...current.filter(item => item.id !== value.id)]);
    } catch (reason) {
      setTaskError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setPlanning(false);
    }
  }

  async function start() {
    if (!task || !workspace) return;
    setStarting(true);
    setTaskError("");
    try {
      const result = await call("task.start", workspace, {
        taskId: task.id,
        ...(needsConfirm ? { confirm: true } : {}),
      }) as { runIds?: string[] };
      const runIds = result.runIds ?? [];
      await studio.refreshRuns();
      setTask(undefined);
      if (runIds.length === 1) studio.openRun(runIds[0]);
      else studio.navigate("runs");
    } catch (reason) {
      setTaskError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setStarting(false);
    }
  }

  function openTask(value: TaskView) {
    setTask(value);
    setText(value.input.text ?? value.input.issue ?? value.input.mr ?? "");
    setTaskError("");
    composer.current?.focus();
  }

  return (
    <div className="home">
      <PageHeader title="首页" />

      {!online ? (
        <div className="home-offline-note">
          <span>暂时读不到设备（与 Engine 断开）</span>
          <Button
            variant="secondary"
            size="sm"
            disabled={studio.connection === "connecting"}
            onClick={studio.reconnect}
          >
            重新连接
          </Button>
        </div>
      ) : (
        <>
          <section className="home-task" aria-label="智能测试任务">
            <div className="home-task-head">
              <span className="home-task-title">
                <Sparkles size={15} strokeWidth={1.75} aria-hidden="true" />
                描述要测什么
              </span>
              <span className="home-task-hint">回车生成计划 · 支持需求文本或链接</span>
            </div>
            <div className="home-task-compose">
              <textarea
                ref={composer}
                className="home-task-input"
                rows={2}
                value={text}
                placeholder="例如：暂停页广告价格为 0 时隐藏购买按钮，补一条用例并跑 Android 和 iOS"
                onChange={event => setText(event.target.value)}
                onKeyDown={event => {
                  if (event.key === "Enter" && !event.shiftKey) {
                    event.preventDefault();
                    void plan();
                  }
                }}
              />
              <div className="home-task-actions">
                <Button
                  variant={task ? "secondary" : "primary"}
                  className="home-task-submit"
                  disabled={planning || !text.trim()}
                  onClick={() => void plan()}
                >
                  {planning ? "生成中…" : "生成计划"}
                </Button>
              </div>
            </div>

            {taskError && (
              <p className="home-task-error" role="alert">
                <CircleAlert size={14} strokeWidth={1.75} aria-hidden="true" />
                {taskError}
              </p>
            )}

            {task && (
              <div className="home-plan">
                <div className="home-plan-head">
                  <div className="home-plan-title">
                    <h2>{task.title}</h2>
                    <span className="home-plan-summary">
                      {planCases.length} 条用例 · {task.devices.length} 台设备
                      {planMocks.length ? ` · ${planMocks.length} 个 Mock` : ""}
                    </span>
                  </div>
                  <div className="home-plan-badges">
                    {newCases.length > 0 && <Badge tone="info">{newCases.length} 条新用例</Badge>}
                    {(task.plannedMocks?.length ?? 0) > 0 && <Badge tone="info">{task.plannedMocks!.length} 个新 Mock</Badge>}
                    {taskMissingBasis(task) > 0 && <Badge tone="warn">{taskMissingBasis(task)} 项缺少依据</Badge>}
                  </div>
                </div>
                <ul className="home-plan-points">
                  {task.points.map((point, index) => (
                    <li className="home-plan-point" key={point.id}>
                      <span className="home-plan-index">{index + 1}</span>
                      <div className="home-plan-copy">
                        <span>{point.text}</span>
                        {(point.cases.length > 0 || point.mocks.length > 0) && (
                          <small>
                            {point.cases.map(caseNameFromPath).join("、")}
                            {point.cases.length > 0 && point.mocks.length > 0 ? " · " : ""}
                            {point.mocks.length > 0 ? "Mock：" + point.mocks.join("、") : ""}
                          </small>
                        )}
                      </div>
                      <div className="home-plan-badges">
                        {!point.basis && <Badge tone="warn">缺少依据</Badge>}
                        {point.new && <Badge tone="info">新用例</Badge>}
                      </div>
                    </li>
                  ))}
                </ul>
                <div className="home-plan-devices">
                  <span>设备</span>
                  <div>
                    {task.devices.map(deviceId => {
                      const device = devices.find(item => item.deviceId === deviceId);
                      return (
                        <span className="home-plan-device" key={deviceId}>
                          <Smartphone size={14} strokeWidth={1.75} aria-hidden="true" />
                          {device?.name ?? deviceId}
                        </span>
                      );
                    })}
                  </div>
                </div>
                {task.warnings?.length ? (
                  <ul className="home-plan-warnings">
                    {task.warnings.map(warning => <li key={warning}>{warning}</li>)}
                  </ul>
                ) : null}
                <div className="home-plan-actions">
                  <span className="home-plan-note">
                    {needsConfirm
                      ? "包含新用例或新 Mock，确认后写入工作区并运行。"
                      : "只跑已有用例，不需要确认。"}
                  </span>
                  <Button variant="primary" disabled={starting} onClick={() => void start()}>
                    {starting ? "..." : needsConfirm ? "确认并运行" : "开始运行"}
                  </Button>
                </div>
              </div>
            )}
          </section>

          <p className="home-vitals">
            <span><strong>{onlineDevices.length}</strong> 台在线设备</span>
            <span><strong>{today}</strong> 次今日运行</span>
            <span><strong>{passRate}</strong> 通过率</span>
            {running > 0 && <span className="home-vitals-live"><strong>{running}</strong> 进行中</span>}
          </p>

          <div className="home-grid">
            <div className="home-col">
            <section className="home-section" aria-labelledby="home-devices-title">
              <div className="home-section-head">
                <h2 id="home-devices-title">我的设备</h2>
                <Button variant="ghost" size="sm" className="home-section-all" onClick={() => studio.navigate("devices")}>
                  全部 <ArrowRight size={14} strokeWidth={1.75} />
                </Button>
              </div>
              {onlineDevices.length ? (
                <div className="home-rows">
                  {onlineDevices.slice(0, 4).map(device => (
                    <button
                      type="button"
                      className="home-row"
                      key={device.deviceId}
                      onClick={() => studio.navigate("devices", { deviceId: device.deviceId })}
                    >
                      <span className="home-row-icon"><Smartphone size={15} strokeWidth={1.75} /></span>
                      <span className="home-row-copy">
                        <strong>{device.name}</strong>
                        <small>{devicePlatformLabel(device.platform)} · {device.kind === "simulator" ? "模拟器" : "真机"}</small>
                      </span>
                      <StatusDot
                        tone={deviceStateMeta(device).tone}
                        label={deviceStateMeta(device).label}
                        title={deviceStateMeta(device).label}
                      />
                    </button>
                  ))}
                  <button type="button" className="home-row home-row--action" onClick={() => studio.navigate("devices")}>
                    <span className="home-row-icon home-row-icon--ghost"><Plus size={15} strokeWidth={1.75} /></span>
                    添加设备
                  </button>
                </div>
              ) : (
                <div className="home-devices-empty">
                  <EmptyState
                    icon={<Smartphone size={32} strokeWidth={1.75} />}
                    title="还没有设备"
                    description="用 USB 连上手机或启动模拟器，会自动出现在这里。"
                    action={<Button variant="secondary" onClick={() => studio.navigate("devices")}>添加设备</Button>}
                  />
                </div>
              )}
            </section>

            {activeTasks.length > 0 && (
              <section className="home-section home-tasks" aria-labelledby="home-tasks-title">
                <div className="home-section-head">
                  <h2 id="home-tasks-title">任务</h2>
                </div>
                <div className="home-rows">
                  {activeTasks.map(item => (
                    <button type="button" className="home-row home-row--task" key={item.id} onClick={() => openTask(item)}>
                      <StatusDot
                        tone={item.status === "running" ? "info" : item.status === "done" ? "ok" : "muted"}
                        label={item.status === "running" ? "进行中" : item.status === "done" ? "已完成" : "待运行"}
                        title={item.status === "running" ? "进行中" : item.status === "done" ? "已完成" : "待运行"}
                      />
                      <span className="home-row-copy">
                        <strong>{item.title}</strong>
                        <small>{item.points.length} 个要点 · {item.devices.length} 台设备</small>
                      </span>
                      <ArrowRight className="home-row-chevron" size={14} strokeWidth={1.75} />
                    </button>
                  ))}
                </div>
              </section>
            )}
            </div>
            <section className="home-section" aria-labelledby="home-runs-title">
              <div className="home-section-head">
                <h2 id="home-runs-title">最近运行</h2>
                <Button variant="ghost" size="sm" className="home-section-all" onClick={() => studio.navigate("runs")}>
                  全部 <ArrowRight size={14} strokeWidth={1.75} />
                </Button>
              </div>
              {runs.length ? (
                <div className="home-rows">
                  {runs.slice(0, 5).map(run => {
                    const status = runStatus(run.status);
                    const names = run.cases.map(caseNameFromPath);
                    const title = names.length === 1
                      ? names[0]
                      : names.length > 1
                        ? `${names[0]} 等 ${names.length} 条`
                        : "空运行";
                    const deviceLine = run.devices.map(id => devices.find(device => device.deviceId === id)?.name ?? id).join("、");
                    return (
                      <button type="button" className="home-row home-row--run" key={run.runId} onClick={() => studio.openRun(run.runId)}>
                        <StatusDot tone={status.tone === "ok" ? "ok" : status.tone === "err" ? "err" : status.tone === "info" ? "info" : "muted"} label={status.label} title={status.label} />
                        <span className="home-row-copy">
                          <strong title={names.join("、") || title}>{title}</strong>
                          <small title={deviceLine}>{deviceLine || "—"}</small>
                        </span>
                        <span className="home-row-time">{relativeTime(run.createdAt ?? run.startedAt)}</span>
                      </button>
                    );
                  })}
                </div>
              ) : (
                <p className="home-empty-line">还没有运行记录。在上方描述要测的内容，计划确认后自动开始。</p>
              )}
            </section>
          </div>

        </>
      )}
      <RunLauncher
        open={launcherOpen}
        onClose={() => setLauncherOpen(false)}
        onStarted={() => { void studio.refreshRuns(); }}
      />
    </div>
  );
}
