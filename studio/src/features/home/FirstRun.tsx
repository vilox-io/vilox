import { useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { ArrowLeft, FileText, FolderPlus, LoaderCircle, MessageSquare, Play, RefreshCw, Smartphone } from "lucide-react";
import { useStudio } from "../../StudioContext";
import { deviceName, deviceStatus, platformLabel } from "../../device-display";
import { localizeDeviceReason } from "../../device-state";
import type { MethodResult } from "../../generated/protocol";
import { routeTarget } from "../../navigation";
import { isRunActive, runNeedsAttention } from "../../run-submission";
import { relativeTime, runStatus, type DeviceView, type Platform } from "../../studio-state";
import { Badge, Banner, Button, PageHeader, Select } from "../../ui";
import { caseApi } from "../cases/api";
import { prepareDevice } from "../device/contracts";
import { ExampleReport } from "./ExampleReport";
import "./first-run.css";

interface FirstRunProps {
  exampleCase: string;
  onOpenChat: () => void;
  onCreateWorkspace: () => void;
  onBack?: () => void;
}

const platformOrder: Platform[] = ["android", "ios", "harmony"];
const setup: Record<Platform, { start: string; tool: string }> = {
  android: { start: "在 Android Studio 的 Device Manager 启动模拟器", tool: "Android SDK Platform-Tools 中的 adb" },
  ios: { start: "在 Xcode 中打开 Simulator", tool: "Xcode 的 simctl 和 iOS 模拟器运行时" },
  harmony: { start: "在 DevEco Studio 的设备管理器启动模拟器", tool: "HarmonyOS SDK 中的 hdc 和模拟器" },
};

function configuredPlatforms(apps: Record<string, string> | undefined) {
  return platformOrder.filter(platform =>
    apps?.[platform]?.trim() || apps?.[`${platform}:simulator`]?.trim()
  );
}

type Selection = { platform: Platform; deviceId?: string; name?: string };
type Phase = "preparing" | "starting";

const submissions = new Map<string, Phase>();
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

function setPhase(key: string, phase?: Phase) {
  if (phase) submissions.set(key, phase);
  else submissions.delete(key);
  for (const listener of listeners) listener();
}

function available(device: DeviceView) {
  return (device.state === "idle" || device.state === "needsPrepare")
    && device.connection !== "offline" && !device.occupiedBy && !device.occupiedRun && !device.occupiedCase;
}

function needsPreparation(device: DeviceView) {
  return device.state === "needsPrepare" || !device.ready;
}

export function FirstRun({ exampleCase, onOpenChat, onCreateWorkspace, onBack }: FirstRunProps) {
  const { workspace, workspaceInfo, online, devices, devicesStatus, deviceFailures, refreshDevices, runs, openRun, navigate } = useStudio();
  const [selection, setSelection] = useState<Selection>();
  const [preview, setPreview] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const availablePlatforms = configuredPlatforms(workspaceInfo?.apps);
  const simulators = devices.filter(item =>
    item.kind === "simulator" && availablePlatforms.includes(item.platform));
  const activeRuns = runs.filter(run => isRunActive(run.status));
  const lastRun = runs.find(run => run.cases.includes(exampleCase));
  const attentionRun = runs.find(run => run.cases.includes(exampleCase) && runNeedsAttention(run));
  const selectionPlatform = selection && availablePlatforms.includes(selection.platform)
    ? selection.platform
    : undefined;
  const candidates = simulators.filter(item => !selectionPlatform || item.platform === selectionPlatform);
  const idle = candidates.filter(item =>
    available(item) && !activeRuns.some(run => run.devices.includes(item.deviceId)));
  const selected = selection?.deviceId
    ? candidates.find(item => item.deviceId === selection.deviceId)
    : idle.find(item => !needsPreparation(item)) ?? idle.find(item => item.state === "idle") ?? idle[0] ?? candidates[0];
  const physical = simulators.length ? undefined : devices.find(item =>
    item.kind === "physical"
    && availablePlatforms.includes(item.platform)
    && (!selectionPlatform || item.platform === selectionPlatform));
  const disconnected = selectionPlatform && selection?.deviceId && !selected ? selection : undefined;
  const failures = deviceFailures.filter(item =>
    !item.debugTarget
    && item.source !== "coredevice"
    && item.source !== "usbmux"
    && availablePlatforms.includes(item.platform));
  const platform = selected?.platform ?? selectionPlatform ?? physical?.platform ?? failures[0]?.platform ?? availablePlatforms[0];
  const failure = failures.find(item => item.platform === platform);
  const activeRun = selected && activeRuns.find(run => run.devices.includes(selected.deviceId));
  const canRun = selected && idle.includes(selected);
  const deviceId = selected?.deviceId ?? selection?.deviceId;
  const submissionKey = JSON.stringify([workspace, deviceId]);
  const phase = useSyncExternalStore(subscribe, () => submissions.get(submissionKey));
  const busy = Boolean(phase) || refreshing;
  const discovering = online && !devices.length && devicesStatus === "loading";

  function choose(value: string) {
    const device = simulators.find(item => item.deviceId === value);
    const nextPlatform = availablePlatforms.find(item => item === value);
    if (device) setSelection(device);
    else if (nextPlatform) setSelection({ platform: nextPlatform });
    else return;
    setError("");
  }

  function showDevices() {
    const target = selected || physical;
    navigate("devices", target ? { deviceId: target.deviceId } : {});
  }

  function hint() {
    if (!online) return "连接引擎后即可选择模拟器。";
    if (discovering) return "正在查找可用的模拟器…";
    if (devicesStatus === "error") return "读取设备列表失败，请点击「刷新设备」。";
    if (phase === "preparing") return "正在为所选模拟器准备执行器…";
    if (phase === "starting") return "正在提交示例…";
    if (disconnected) return "所选模拟器已断开。请启动后刷新设备，或换一台模拟器。";
    if (activeRun) return "这台模拟器有进行中的任务。可以查看进度或换一台模拟器。";
    if (selected && !canRun) return deviceStatus(selected).detail;
    if (selected) return needsPreparation(selected)
      ? "Vilox 会在所选模拟器上准备执行器并按需安装 Lab App。"
      : "执行器已就绪。运行时会按需安装 Lab App。";
    if (!platform) return "当前示例还没有配置平台包名，请先在应用管理中补充。";
    const guide = failure
      ? `${localizeDeviceReason(failure.message || failure.code)}。请检查 ${setup[platform].tool}。`
      : `${setup[platform].start}，然后刷新设备。`;
    return physical ? `仅检测到真机 ${deviceName(physical)}。运行示例需要模拟器。${guide}` : guide;
  }

  async function start() {
    if (!online || !selected || !canRun || refreshing || submissions.has(submissionKey)) return;
    const current = () => mounted.current && routeTarget(window.location.hash).page === "overview";
    setSelection(selected);
    setError("");
    try {
      if (needsPreparation(selected)) {
        setPhase(submissionKey, "preparing");
        const result = await prepareDevice(workspace, selected.deviceId) as MethodResult<"device.prepare">;
        if (!current()) return;
        if (result?.ok !== true) throw new Error(result?.reason || "执行器未就绪");
      }
      setPhase(submissionKey, "starting");
      const run = await caseApi.runStart(workspace, exampleCase, [selected.deviceId]);
      if (!run?.runId) throw new Error("引擎未返回运行编号");
      if (current()) openRun(run.runId);
    } catch (reason) {
      if (!current()) return;
      const action = submissions.get(submissionKey) === "preparing" ? "准备设备" : "启动示例";
      const message = reason instanceof Error ? reason.message : String(reason);
      setError(`${action}失败，${localizeDeviceReason(message)}`);
    } finally {
      setPhase(submissionKey);
    }
  }

  const harmonyTarget = platform === "harmony";
  const history = [lastRun, attentionRun].filter((run, index) =>
    run && run !== activeRun && (index === 0 || run !== lastRun));

  return (
    <div className="home first-run">
      <PageHeader
        title="首页"
        actions={
          <>
            {onBack && (
              <Button variant="ghost" icon={<ArrowLeft size={15} />} onClick={onBack}>
                返回应用
              </Button>
            )}
            <Button variant="ghost" icon={<MessageSquare size={15} />} onClick={onOpenChat}>
              进入 AI 会话
            </Button>
          </>
        }
      />
      <div className="first-run-body">
        <section className="first-run-content" aria-labelledby="first-run-title">
          <h2 id="first-run-title">运行第一个示例</h2>
          <p className="first-run-summary">
            在 Lab App 输入 <code>Vilox</code>，检查昵称回显。示例可离线运行。
          </p>
          <dl className="first-run-target">
            <div className="first-run-target-row">
              <dt>运行目标</dt>
              <dd>登录表单显示输入的昵称</dd>
            </div>
            <div className="first-run-target-row">
              <dt>用例</dt>
              <dd><code>{exampleCase}</code></dd>
            </div>
          </dl>

          <div className="first-run-label">
            <label htmlFor="first-run-device">模拟器</label>
            <Button
              size="sm"
              variant="ghost"
              icon={<RefreshCw size={13} className={refreshing ? "home-send-spinner" : undefined} />}
              disabled={!online || busy || discovering}
              onClick={() => {
                setRefreshing(true);
                void refreshDevices().then(() => setError("")).finally(() => setRefreshing(false));
              }}
            >
              刷新设备
            </Button>
          </div>
          <div className="first-run-controls">
            <Select
              id="first-run-device"
              aria-describedby="first-run-hint"
              value={discovering ? "" : deviceId ?? platform ?? ""}
              disabled={!online || busy || discovering || !availablePlatforms.length}
              onChange={event => choose(event.target.value)}
            >
              {discovering && <option value="">正在发现设备…</option>}
              {!discovering && !availablePlatforms.length && <option value="">未配置平台</option>}
              {disconnected && <option value={disconnected.deviceId} disabled>{disconnected.name} · 已断开</option>}
              {simulators.map(item => (
                <option key={item.deviceId} value={item.deviceId}>
                  {platformLabel(item.platform)} · {deviceName(item)} · {deviceStatus(item).label}
                </option>
              ))}
              {availablePlatforms.filter(value => !simulators.some(item => item.platform === value)).map(value => (
                <option key={value} value={value}>{platformLabel(value)} · 未发现模拟器</option>
              ))}
            </Select>
            {phase || canRun ? (
              <Button
                variant="primary"
                icon={phase ? <LoaderCircle size={16} className="home-send-spinner" /> : <Play size={16} />}
                disabled={!online || busy}
                onClick={() => void start()}
              >
                {phase === "preparing" ? "准备设备…" : phase === "starting" ? "启动示例…" : "运行示例"}
              </Button>
            ) : activeRun ? (
              <Button variant="primary" disabled={!online || busy} onClick={() => openRun(activeRun.runId)}>
                查看运行
              </Button>
            ) : (
              <Button variant="primary" icon={<Smartphone size={16} />} disabled={!online || busy} onClick={showDevices}>
                {physical && available(physical) && needsPreparation(physical) ? "前往准备真机" : "查看设备"}
              </Button>
            )}
          </div>
          <p id="first-run-hint" className="first-run-hint" role="status">{hint()}</p>
          {harmonyTarget && (
            <p className="first-run-harmony-note">
              首次使用时，先在模拟器输入框唤起键盘，完成布局选择。Celia Keyboard 可选「Use Basic mode」。
            </p>
          )}
          {error && (
            <Banner tone="err" action={<Button size="sm" onClick={showDevices}>检查设备</Button>}>
              {error}
            </Banner>
          )}

          <div className="first-run-actions">
            <Button variant="ghost" icon={<FileText size={15} />} disabled={!!phase} onClick={() => setPreview(true)}>
              查看示例报告
            </Button>
            <Button variant="ghost" icon={<FolderPlus size={15} />} disabled={!online || !!phase} onClick={onCreateWorkspace}>
              使用自己的 App
            </Button>
          </div>

          {history.map(run => {
            if (!run) return null;
            const status = runStatus(run.status);
            return (
              <div className="first-run-evidence" key={run.runId}>
                <span>{run === lastRun ? "你的上次运行" : "最近异常"}</span>
                <Badge tone={status.tone}>{status.label}</Badge>
                {run.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                {!!run.cleanupErrors?.length && <Badge tone="warn">清理异常</Badge>}
                <span>{relativeTime(run.createdAt)}</span>
                <Button variant="ghost" size="sm" disabled={!online || !!phase} onClick={() => openRun(run.runId)}>
                  {run === lastRun ? "查看这次运行" : "查看异常运行"}
                </Button>
              </div>
            );
          })}
        </section>
      </div>
      {preview && <ExampleReport onClose={() => setPreview(false)} />}
    </div>
  );
}
