import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowRight,
  CircleAlert,
  MousePointer2,
  Play,
  Plus,
  RadioTower,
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
  StatStrip,
  StatusDot,
} from "../ui";
import { RunLauncher } from "./RunLauncher";
import "../styles/home.css";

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

function taskStatusTone(status: string) {
  if (status === "running") return "info" as const;
  if (status === "done") return "ok" as const;
  return "muted" as const;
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
      <PageHeader
        title="首页"
        description="描述要测的内容，或者直接查看设备和运行。"
      />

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
                <Sparkles size={16} strokeWidth={1.75} aria-hidden="true" />
                描述要测什么
              </span>
              <span className="home-task-hint">一句话、需求文本或外部引用（PROJ-123 / 链接）· 回车生成计划</span>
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
              <Button
                variant={task ? "secondary" : "primary"}
                className="home-task-submit"
                disabled={planning || !text.trim()}
                onClick={() => void plan()}
              >
                {planning ? "..." : "生成计划"}
              </Button>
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

          <div className="home-stats">
            <StatStrip
              ariaLabel="首页概况"
              items={[
                { label: "在线设备", value: onlineDevices.length },
                { label: "今日运行", value: today },
                { label: "通过率", value: runPassRate(runs) },
                { label: "进行中", value: running, tone: running ? "info" : undefined },
              ]}
            />
          </div>

          <div className="home-entries">
            <button type="button" className="home-entry" onClick={() => setLauncherOpen(true)}>
              <span className="home-entry-icon"><Play size={18} strokeWidth={1.75} /></span>
              <span className="home-entry-copy">
                <strong>跑用例</strong>
                <span>选用例和设备，开始一次运行。</span>
              </span>
              <ArrowRight className="home-entry-arrow" size={16} strokeWidth={1.75} />
            </button>
            <button type="button" className="home-entry" onClick={() => studio.navigate("network")}>
              <span className="home-entry-icon"><RadioTower size={18} strokeWidth={1.75} /></span>
              <span className="home-entry-copy">
                <strong>抓包</strong>
                <span>查看手机或电脑的请求，改 Mock。</span>
              </span>
              <ArrowRight className="home-entry-arrow" size={16} strokeWidth={1.75} />
            </button>
            <button type="button" className="home-entry" onClick={() => studio.navigate("devices")}>
              <span className="home-entry-icon"><MousePointer2 size={18} strokeWidth={1.75} /></span>
              <span className="home-entry-copy">
                <strong>手工调试</strong>
                <span>选一台设备，在检查器里查看和操作。</span>
              </span>
              <ArrowRight className="home-entry-arrow" size={16} strokeWidth={1.75} />
            </button>
          </div>

          <div className="home-grid">
            <section className="home-section" aria-labelledby="home-devices-title">
              <div className="home-section-head">
                <h2 id="home-devices-title">我的设备</h2>
                <Button variant="ghost" size="sm" className="home-section-all" onClick={() => studio.navigate("devices")}>
                  全部 <ArrowRight size={14} strokeWidth={1.75} />
                </Button>
              </div>
              {onlineDevices.length ? (
                <div className="home-devices">
                  {onlineDevices.slice(0, 4).map(device => (
                    <button
                      type="button"
                      className="home-device"
                      key={device.deviceId}
                      onClick={() => studio.navigate("devices", { deviceId: device.deviceId })}
                    >
                      <span className="home-device-icon"><Smartphone size={16} strokeWidth={1.75} /></span>
                      <span className="home-device-copy">
                        <strong>{device.name}</strong>
                        <small>{device.platform === "android" ? "Android" : device.platform === "ios" ? "iOS" : "HarmonyOS"} · {device.kind === "simulator" ? "模拟器" : "真机"}</small>
                      </span>
                      <StatusDot
                        tone={device.state === "running" ? "info" : device.state === "needsPrepare" ? "warn" : "ok"}
                        label={device.state === "running" ? "运行中" : device.state === "needsPrepare" ? "需要准备" : "空闲"}
                      />
                    </button>
                  ))}
                  <button type="button" className="home-device-add" onClick={() => studio.navigate("devices")}>
                    <Plus size={16} strokeWidth={1.75} />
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

            <section className="home-section" aria-labelledby="home-runs-title">
              <div className="home-section-head">
                <h2 id="home-runs-title">最近运行</h2>
                <Button variant="ghost" size="sm" className="home-section-all" onClick={() => studio.navigate("runs")}>
                  全部 <ArrowRight size={14} strokeWidth={1.75} />
                </Button>
              </div>
              {runs.length ? (
                <div className="home-run-list">
                  {runs.slice(0, 5).map(run => {
                    const status = runStatus(run.status);
                    return (
                      <button type="button" className="home-run-row" key={run.runId} onClick={() => studio.openRun(run.runId)}>
                        <StatusDot tone={status.tone === "ok" ? "ok" : status.tone === "err" ? "err" : status.tone === "info" ? "info" : "muted"} label={status.label} />
                        <span className="home-run-title">{run.cases.length === 1 ? caseNameFromPath(run.cases[0]) : `${run.cases.length} 条用例`}</span>
                        <span className="home-run-device">{run.devices.map(id => devices.find(device => device.deviceId === id)?.name ?? id).join("、") || "—"}</span>
                        <span className="home-run-time">{relativeTime(run.createdAt ?? run.startedAt)}</span>
                      </button>
                    );
                  })}
                </div>
              ) : (
                <p className="home-empty-line">还没有运行记录。</p>
              )}
            </section>
          </div>

          <section className="home-section home-tasks" aria-labelledby="home-tasks-title">
            <div className="home-section-head">
              <h2 id="home-tasks-title">进行中和最近的任务</h2>
            </div>
            {activeTasks.length ? (
              <div className="home-task-list">
                {activeTasks.map(item => (
                  <button type="button" className="home-task-row" key={item.id} onClick={() => openTask(item)}>
                    <Badge tone={taskStatusTone(item.status)}>
                      {item.status === "running" ? "进行中" : item.status === "done" ? "已完成" : "待运行"}
                    </Badge>
                    <span className="home-task-row-title">{item.title}</span>
                    <span className="home-task-row-meta">{item.points.length} 个要点 · {item.devices.length} 台设备</span>
                  </button>
                ))}
              </div>
            ) : (
              <p className="home-empty-line">还没有任务。在上方描述要测的内容。</p>
            )}
          </section>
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
