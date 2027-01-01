import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Download,
  FileCode,
  FileText,
  FolderPlus,
  LoaderCircle,
  MessageSquare,
  Play,
  RefreshCw,
  Smartphone,
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import { outcomeUnknown } from "../../bridge";
import { deviceName, deviceStatus, platformLabel } from "../../device-display";
import { deviceErrorMessage, localizeDeviceReason } from "../../device-state";
import type { MethodResult } from "../../generated/protocol";
import { isRunActive, runNeedsAttention, startRun } from "../../run-submission";
import {
  relativeTime,
  runStatus,
  type DeviceView,
  type Platform,
  type RunSummary,
} from "../../studio-state";
import { Badge, Banner, Button, PageHeader, Select, StatusDot } from "../../ui";
import { prepareDevice } from "../device/contracts";
import { ExampleReport } from "./ExampleReport";
import {
  LabPlatformCard,
  RUN_PLATFORMS,
  RUN_PLATFORM_META,
  joinPlatformNames,
} from "./FirstRunSetup";
import "./first-run.css";

interface FirstRunProps {
  exampleCase: string;
  onOpenChat: () => void;
  onCreateWorkspace: () => void;
  onBack?: () => void;
}

type Phase =
  | { kind: "installing"; platforms: Platform[] }
  | { kind: "refreshing" }
  | { kind: "preparing"; count: number }
  | { kind: "starting"; count: number };

type DeviceChoices = Partial<Record<Platform, string>>;

type SelectedTarget = {
  platform: Platform;
  device: DeviceView;
};

function installedPlatformsFrom(apps?: Record<string, string>) {
  return RUN_PLATFORMS.filter(platform => Boolean(apps?.[platform]?.trim()));
}

function availableSimulator(device: DeviceView) {
  return device.kind === "simulator"
    && (device.state === "idle" || device.state === "needsPrepare")
    && device.connection !== "offline"
    && !device.occupiedBy
    && !device.occupiedRun
    && !device.occupiedCase;
}

function needsPreparation(device: DeviceView) {
  return device.state === "needsPrepare" || !device.ready;
}

function simulatorStatus(device: DeviceView) {
  const status = deviceStatus(device);
  if (availableSimulator(device) && needsPreparation(device)) {
    return { ...status, tone: "warn" as const, label: "需准备" };
  }
  return status;
}

function preferredSimulator(candidates: DeviceView[]) {
  return candidates.find(item => !needsPreparation(item))
    ?? candidates.find(item => item.state === "idle")
    ?? candidates[0];
}

function busyDeviceSet(runs: RunSummary[]) {
  return new Set(runs.filter(run => isRunActive(run.status)).flatMap(run => run.devices));
}

function selectableSimulators(
  devices: DeviceView[],
  platform: Platform,
  busyDeviceIds: Set<string>,
) {
  return devices.filter(device =>
    device.platform === platform
    && device.kind === "simulator"
    && availableSimulator(device)
    && !busyDeviceIds.has(device.deviceId));
}

function reconcileChoices(
  current: DeviceChoices,
  devices: DeviceView[],
  busyDeviceIds: Set<string>,
) {
  let next: DeviceChoices | undefined;
  for (const platform of RUN_PLATFORMS) {
    // Discovery can supply an initial choice. Replacing an existing target
    // requires an explicit selection, even after it goes offline.
    if (current[platform]) continue;
    const preferred = preferredSimulator(selectableSimulators(devices, platform, busyDeviceIds));
    if (preferred) {
      next ??= { ...current };
      next[platform] = preferred.deviceId;
    }
  }
  return next ?? current;
}

function blockedSimulatorLabel(device: DeviceView, busyDeviceIds: Set<string>) {
  if (busyDeviceIds.has(device.deviceId)) return "模拟器正在运行任务";
  if (device.connection === "offline") return "模拟器离线";
  if (device.state === "error") return "模拟器出错";
  if (device.state === "running" || device.occupiedBy || device.occupiedRun || device.occupiedCase) {
    return "模拟器占用中";
  }
  return simulatorStatus(device).label;
}

function simulatorUnavailableMessage(
  platform: Platform,
  devices: DeviceView[],
  busyDeviceIds: Set<string>,
) {
  const label = platformLabel(platform);
  const simulators = devices.filter(device => device.platform === platform && device.kind === "simulator");
  if (simulators.length === 0) return `${label} 模拟器尚未启动，请启动后重试`;
  const priority = (device: DeviceView) => {
    const blocked = blockedSimulatorLabel(device, busyDeviceIds);
    if (blocked === "模拟器正在运行任务") return 0;
    if (blocked === "模拟器占用中") return 1;
    if (blocked === "模拟器离线") return 2;
    if (blocked === "模拟器出错") return 3;
    return 4;
  };
  const device = [...simulators].sort((left, right) => priority(left) - priority(right))[0];
  const blocked = blockedSimulatorLabel(device, busyDeviceIds);
  if (blocked === "模拟器正在运行任务") {
    return `${label} 模拟器正在运行任务，请等待当前任务结束后再试`;
  }
  if (blocked === "模拟器占用中") {
    const detail = deviceStatus(device).detail.replace(/。$/, "");
    return `${label} 模拟器占用中：${detail}`;
  }
  if (blocked === "模拟器离线") return `${label} 模拟器已离线，请重新启动后重试`;
  if (blocked === "模拟器出错") return `${label} 模拟器出错，请先处理设备状态后再试`;
  return `${label} 模拟器当前不可用，请先处理设备状态后再试`;
}

function stoppedSimulatorSummary(
  platforms: Platform[],
  devices: DeviceView[],
  busyDeviceIds: Set<string>,
) {
  const absent = platforms.filter(platform =>
    !devices.some(device => device.platform === platform && device.kind === "simulator"));
  const blocked = platforms.filter(platform => !absent.includes(platform));
  const parts: string[] = [];
  if (absent.length > 0) parts.push(`${joinPlatformNames(absent)} 模拟器尚未启动`);
  for (const platform of blocked) {
    if (selectableSimulators(devices, platform, busyDeviceIds).length > 0) {
      parts.push(`${platformLabel(platform)} 原模拟器已不可用，请重新选择`);
    } else {
      parts.push(simulatorUnavailableMessage(platform, devices, busyDeviceIds));
    }
  }
  return parts.join("；");
}

function selectTargets(
  platforms: Platform[],
  devices: DeviceView[],
  busyDeviceIds: Set<string>,
  choices: DeviceChoices,
) {
  return platforms.flatMap(platform => {
    const candidates = selectableSimulators(devices, platform, busyDeviceIds);
    const chosen = candidates.find(device => device.deviceId === choices[platform]);
    return chosen ? [{ platform, device: chosen }] : [];
  });
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function stageText(phase: Phase) {
  switch (phase.kind) {
    case "installing":
      return `正在下载并安装 ${joinPlatformNames(phase.platforms)}，完成后会重新检测三端模拟器…`;
    case "refreshing":
      return "正在重新检测三端模拟器…";
    case "preparing":
      return `正在并发准备 ${phase.count} 台模拟器…`;
    case "starting":
      return `正在提交 ${phase.count} 台模拟器的示例运行…`;
  }
}

const PREPARE_NOTE = "首次运行会自动在此模拟器准备执行器。";

export function FirstRun({ exampleCase, onOpenChat, onCreateWorkspace, onBack }: FirstRunProps) {
  const {
    workspace,
    workspaceInfo,
    online,
    busy: studioBusy,
    agentDisabled,
    setError: setStudioError,
    devices,
    devicesStatus,
    deviceFailures,
    refreshDevices,
    refreshRuns,
    installLab,
    runs,
    openRun,
    navigate,
  } = useStudio();

  const [selectedPlatforms, setSelectedPlatforms] = useState<Platform[]>(() => {
    const installed = installedPlatformsFrom(workspaceInfo?.apps);
    return installed.length ? installed : ["android", "ios"];
  });
  const [deviceChoices, setDeviceChoices] = useState<DeviceChoices>({});
  const [phase, setPhase] = useState<Phase>();
  const [actionError, setActionError] = useState("");
  const [unconfirmed, setUnconfirmed] = useState("");
  const [installStop, setInstallStop] = useState<{
    installed: Platform[];
    simulators: Platform[];
  }>();
  const [preview, setPreview] = useState(false);
  const mounted = useRef(true);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    const busyIds = busyDeviceSet(runs);
    setDeviceChoices(current => reconcileChoices(current, devices, busyIds));
  }, [devices, runs]);


  const installedPlatforms = installedPlatformsFrom(workspaceInfo?.apps);
  const sourceVersion = workspaceInfo?.exampleVersion?.trim();
  const busyDeviceIds = busyDeviceSet(runs);
  const lastRun = runs.find(run => run.cases.includes(exampleCase));
  const attentionRun = runs.find(run => run.cases.includes(exampleCase) && runNeedsAttention(run));
  const history = [lastRun, attentionRun].filter((run, index): run is RunSummary =>
    Boolean(run) && (index === 0 || run !== lastRun));
  const missingSelected = selectedPlatforms.filter(platform => !installedPlatforms.includes(platform));

  function simulatorsFor(platform: Platform) {
    if (devicesStatus === "error") return [];
    return devices.filter(device => device.platform === platform && device.kind === "simulator");
  }

  function selectableFor(platform: Platform) {
    if (devicesStatus === "error") return [];
    return selectableSimulators(devices, platform, busyDeviceIds);
  }

  function chosenFor(platform: Platform) {
    const candidates = selectableFor(platform);
    const selectedId = deviceChoices[platform];
    return selectedId
      ? candidates.find(device => device.deviceId === selectedId)
      : preferredSimulator(candidates);
  }

  const selectedViews = selectedPlatforms.map(platform => {
    const candidates = selectableFor(platform);
    const chosen = chosenFor(platform);
    return { platform, candidates, chosen };
  });
  const missingSimulatorPlatforms = selectedViews
    .filter(item => !item.chosen)
    .map(item => item.platform);
  const readyTargets: SelectedTarget[] = selectedViews.flatMap(item =>
    item.chosen ? [{ platform: item.platform, device: item.chosen }] : []);
  const targetsToPrepare = readyTargets.filter(target => needsPreparation(target.device));
  const missingSimulatorKey = missingSimulatorPlatforms.join(",");
  const discovering = online && devicesStatus === "loading" && !devices.length;
  const devicesUnavailable = devicesStatus === "error";
  const working = Boolean(phase) || studioBusy;

  function stillActive(sourceWorkspace: string) {
    return mounted.current && workspaceRef.current === sourceWorkspace;
  }

  useEffect(() => {
    if (!installStop) return;
    const missing = new Set(missingSimulatorKey ? missingSimulatorKey.split(",") as Platform[] : []);
    const remaining = installStop.simulators.filter(platform => missing.has(platform));
    if (!remaining.length) setInstallStop(undefined);
    else if (remaining.length !== installStop.simulators.length) {
      setInstallStop({ ...installStop, simulators: remaining });
    }
  }, [missingSimulatorKey, installStop]);

  function changePlatforms(next: Platform[]) {
    setActionError("");
    setInstallStop(undefined);
    setSelectedPlatforms(RUN_PLATFORMS.filter(platform => next.includes(platform)));
  }

  function togglePlatform(platform: Platform, checked: boolean) {
    changePlatforms(checked
      ? [...selectedPlatforms, platform]
      : selectedPlatforms.filter(item => item !== platform));
  }

  function chooseDevice(platform: Platform, deviceId: string) {
    setActionError("");
    setInstallStop(undefined);
    setDeviceChoices(current => ({ ...current, [platform]: deviceId }));
  }

  function showDevices() {
    const missingPlatform = missingSimulatorPlatforms[0];
    const target = missingPlatform
      ? simulatorsFor(missingPlatform)[0]
      : readyTargets[0]?.device;
    navigate("devices", target ? { deviceId: target.deviceId } : {});
  }

  function openExampleCase() {
    setPreview(false);
    navigate("cases", {
      casesTab: "mine",
      casePath: exampleCase,
      workspaceId: workspace,
    });
  }

  function primaryLabel() {
    if (phase?.kind === "installing") return `正在安装 ${joinPlatformNames(phase.platforms)}…`;
    if (phase?.kind === "refreshing") return "正在重新检测设备…";
    if (phase?.kind === "preparing") return "正在准备模拟器…";
    if (phase?.kind === "starting") return phase.count > 1 ? "正在提交并发运行…" : "正在提交示例…";
    if (studioBusy) return "正在处理…";
    if (!online) return "连接引擎后继续";
    if (selectedPlatforms.length === 0) return "选择要运行的平台";
    if (discovering) return "正在检测设备…";
    if (missingSelected.length > 0) return installedPlatforms.length === 0 ? "安装并运行示例" : "添加平台并运行";
    if (devicesStatus === "error" || missingSimulatorPlatforms.length > 0) return "重新检测设备";
    if (targetsToPrepare.length > 0) return "准备并运行示例";
    if (selectedPlatforms.length > 1) return "并发运行示例";
    return "运行示例";
  }

  function primaryIcon() {
    if (phase || studioBusy || discovering) {
      return <LoaderCircle size={16} className="home-send-spinner" />;
    }
    if (missingSelected.length > 0) return <Download size={16} />;
    if (devicesStatus === "error" || missingSimulatorPlatforms.length > 0) return <RefreshCw size={16} />;
    return <Play size={16} />;
  }

  function disabledReason() {
    if (!online) return "引擎未连接";
    if (working) return "正在处理当前操作";
    if (selectedPlatforms.length === 0) return "请至少选择一个平台";
    if (discovering) return "正在检测三端模拟器";
    return undefined;
  }

  function hint() {
    if (!online) return "连接引擎后即可添加平台、检测模拟器并运行示例。";
    if (phase?.kind === "installing") {
      return "只下载缺少的平台。安装完成后会重新检测模拟器；全部可用时继续准备并运行，缺少任一模拟器则停止，不提交半套运行。";
    }
    if (phase?.kind === "refreshing") {
      return "刷新后只有所选平台全部存在可用模拟器，才会准备并提交运行。";
    }
    if (phase?.kind === "preparing") {
      return "全部所需执行器准备完成后，会一次提交多设备运行。";
    }
    if (phase?.kind === "starting") {
      return "引擎正在创建运行，完成后会自动打开运行详情。";
    }
    if (studioBusy) return "正在处理当前操作，请稍候。";
    if (selectedPlatforms.length === 0) return "至少选择一个验证平台。";
    if (discovering) return "正在检测 Android、iOS 与 HarmonyOS 模拟器…";
    if (missingSelected.length > 0) {
      const installText = `将下载并安装缺少的 ${joinPlatformNames(missingSelected)}。`;
      if (devicesStatus === "error") {
        return `${installText}设备列表刷新失败；安装完成后会重新检测所选模拟器，全部可用时才会准备并运行。`;
      }
      if (missingSimulatorPlatforms.length > 0) {
        return `${installText}${joinPlatformNames(missingSimulatorPlatforms)} 模拟器当前不可用；安装完成后会重新检测，若仍缺少任何所选模拟器则停止，不提交半套运行。`;
      }
      return `${installText}安装完成后会并发准备并运行所选 ${selectedPlatforms.length} 台模拟器。`;
    }
    if (devicesStatus === "error") return "读取设备列表失败，请点击「重新检测设备」。";
    if (missingSimulatorPlatforms.length > 0) {
      const summary = stoppedSimulatorSummary(missingSimulatorPlatforms, devices, busyDeviceIds);
      if (installStop) {
        return `${summary}。安装完成后已停止，未提交运行。请处理设备后点击「重新检测设备」。`;
      }
      return `${summary}。请先处理对应模拟器，再点击「重新检测设备」。`;
    }
    if (targetsToPrepare.length > 0) {
      return selectedPlatforms.length > 1
        ? `将为 ${targetsToPrepare.length} 台模拟器准备执行器，然后一次提交 ${selectedPlatforms.length} 台设备并发运行。`
        : "将先准备执行器，然后运行示例。";
    }
    return selectedPlatforms.length > 1
      ? `所选 ${selectedPlatforms.length} 台模拟器均已就绪，将一次提交多设备并发运行。`
      : "模拟器已就绪，将直接运行示例。";
  }

  async function readFreshState(sourceWorkspace: string) {
    const [latestDevices, latestRuns] = await Promise.all([refreshDevices(), refreshRuns()]);
    if (!stillActive(sourceWorkspace)) return undefined;
    if (!latestDevices || !latestRuns) {
      setActionError("无法读取最新设备与运行状态，未提交运行。请稍后重试。");
      return undefined;
    }
    return { devices: latestDevices, runs: latestRuns };
  }

  async function recheckDevices() {
    if (!online || working) return;
    const sourceWorkspace = workspace;
    setActionError("");
    setInstallStop(undefined);
    setStudioError("");
    setPhase({ kind: "refreshing" });
    try {
      await refreshDevices();
    } finally {
      if (stillActive(sourceWorkspace)) setPhase(undefined);
    }
  }

  async function prepareAndStart(targets: SelectedTarget[], sourceWorkspace: string) {
    const needsWork = targets.filter(target => needsPreparation(target.device));
    let verified = targets;
    if (needsWork.length > 0) {
      setPhase({ kind: "preparing", count: needsWork.length });
      const results = await Promise.allSettled(needsWork.map(async target => {
        const result = await prepareDevice(sourceWorkspace, target.device.deviceId) as MethodResult<"device.prepare">;
        if (result?.ok !== true) {
          throw new Error(result?.reason || "执行器未就绪");
        }
      }));
      if (!stillActive(sourceWorkspace)) return;
      const failures = results.flatMap((result, index) => {
        if (result.status === "fulfilled") return [];
        const target = needsWork[index];
        return [
          `${platformLabel(target.platform)} 模拟器准备失败，${localizeDeviceReason(messageOf(result.reason), target.device)}`,
        ];
      });
      if (failures.length > 0) {
        setActionError(`${failures.join("；")}。处理后可重新运行。`);
        return;
      }
      setPhase({ kind: "refreshing" });
      const fresh = await readFreshState(sourceWorkspace);
      if (!fresh) return;
      const latestBusyIds = busyDeviceSet(fresh.runs);
      const unavailable: string[] = [];
      const rechecked: SelectedTarget[] = [];
      for (const target of targets) {
        const latest = fresh.devices.find(device => device.deviceId === target.device.deviceId);
        if (!latest || latest.platform !== target.platform) {
          unavailable.push(`${platformLabel(target.platform)} 模拟器已离线或断开，请重新启动后重试`);
          continue;
        }
        if (latestBusyIds.has(latest.deviceId) || !availableSimulator(latest)) {
          unavailable.push(simulatorUnavailableMessage(target.platform, [latest], latestBusyIds));
          continue;
        }
        if (needsPreparation(latest)) {
          unavailable.push(`${platformLabel(target.platform)} 模拟器执行器仍未就绪，请重新准备后再试`);
          continue;
        }
        rechecked.push({ platform: target.platform, device: latest });
      }
      if (unavailable.length > 0) {
        setActionError(`${unavailable.join("；")}。未提交运行。`);
        return;
      }
      verified = rechecked;
    }
    setPhase({ kind: "starting", count: verified.length });
    try {
      const run = await startRun(sourceWorkspace, {
        cases: [exampleCase],
        deviceIds: verified.map(target => target.device.deviceId),
        requireDevicesIdle: true,
      });
      if (stillActive(sourceWorkspace)) openRun(run.runId);
    } catch (reason) {
      if (!stillActive(sourceWorkspace)) return;
      if (outcomeUnknown(reason)) {
        setUnconfirmed("未收到明确回执，示例运行可能已经开始。请先核对运行记录。" + messageOf(reason));
        return;
      }
      setActionError(`启动示例失败，${deviceErrorMessage(reason, undefined, messageOf(reason))}。处理后可重新运行。`);
    }
  }

  async function handlePrimary() {
    if (!online || working || selectedPlatforms.length === 0 || discovering) return;
    const sourceWorkspace = workspace;
    const selected = selectedPlatforms;
    const choices = { ...deviceChoices };
    for (const { platform, device } of readyTargets) choices[platform] = device.deviceId;
    const awaitingFirstSimulator = selected.filter(platform =>
      missingSelected.length > 0 && devicesStatus !== "error" && !choices[platform] && simulatorsFor(platform).length === 0);
    setActionError("");
    setInstallStop(undefined);
    setStudioError("");
    try {
      if (missingSelected.length > 0) {
        const missing = missingSelected;
        setPhase({ kind: "installing", platforms: missing });
        const result = await installLab(missing, sourceWorkspace);
        if (!result || !stillActive(sourceWorkspace)) return;
        if (result.workspace.workspaceId !== sourceWorkspace) {
          navigate("overview", { workspaceId: result.workspace.workspaceId });
          return;
        }
      } else if (devicesStatus === "error" || missingSimulatorPlatforms.length > 0) {
        await recheckDevices();
        return;
      }
      setPhase({ kind: "refreshing" });
      const fresh = await readFreshState(sourceWorkspace);
      if (!fresh) return;
      const nextBusyIds = busyDeviceSet(fresh.runs);
      for (const platform of awaitingFirstSimulator) {
        const first = preferredSimulator(selectableSimulators(fresh.devices, platform, nextBusyIds));
        if (first) choices[platform] = first.deviceId;
      }
      const targets = selectTargets(selected, fresh.devices, nextBusyIds, choices);
      const unavailable = selected.filter(platform => !targets.some(target => target.platform === platform));
      if (unavailable.length > 0) {
        if (missingSelected.length > 0 && unavailable.every(platform => !choices[platform])) {
          setInstallStop({ installed: missingSelected, simulators: unavailable });
          return;
        }
        const details = unavailable.map(platform =>
          choices[platform]
            ? `所选 ${platformLabel(platform)} 模拟器已不可用，请重新选择`
            : simulatorUnavailableMessage(platform, fresh.devices, nextBusyIds));
        setActionError(`${details.join("；")}。未提交运行。`);
        return;
      }
      setDeviceChoices(choices);
      await prepareAndStart(targets, sourceWorkspace);
    } catch (reason) {
      if (stillActive(sourceWorkspace)) {
        setActionError(`运行示例失败，${deviceErrorMessage(reason, undefined, messageOf(reason))}。处理后可重新运行。`);
      }
    } finally {
      if (mounted.current) setPhase(undefined);
    }
  }

  const failures = deviceFailures.filter(item =>
    !item.debugTarget
    && item.source !== "coredevice"
    && item.source !== "usbmux"
    && RUN_PLATFORMS.includes(item.platform));

  return (
    <div className="home first-run first-run-verify">
      <PageHeader
        title="首页"
        actions={
          <>
            {onBack && (
              <Button variant="ghost" icon={<ArrowLeft size={15} />} onClick={onBack}>
                返回应用
              </Button>
            )}
            {!agentDisabled && (
              <Button variant="ghost" icon={<MessageSquare size={15} />} onClick={onOpenChat}>
                进入 AI 会话
              </Button>
            )}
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
            <div className="first-run-target-row">
              <dt>来源版本</dt>
              <dd>{sourceVersion ? `v${sourceVersion}` : "未知"}</dd>
            </div>
          </dl>

          <div className="first-run-label">
            <span>验证平台</span>
            <Button
              size="sm"
              variant="ghost"
              icon={<RefreshCw size={13} className={phase?.kind === "refreshing" ? "home-send-spinner" : undefined} />}
              disabled={!online || working || discovering}
              disabledReason={!online ? "引擎未连接" : working ? "正在处理当前操作" : discovering ? "正在检测设备" : undefined}
              onClick={() => void recheckDevices()}
            >
              {phase?.kind === "refreshing" ? "检测中…" : "重新检测设备"}
            </Button>
          </div>

          <div className="first-run-platform-grid" role="group" aria-label="验证平台">
            {RUN_PLATFORMS.map(platform => {
              const installed = installedPlatforms.includes(platform);
              const selected = selectedPlatforms.includes(platform);
              const candidates = selectableFor(platform);
              const chosen = chosenFor(platform);
              const simulators = simulatorsFor(platform);
              const blocked = simulators.filter(device =>
                !candidates.some(candidate => candidate.deviceId === device.deviceId));
              const physical = devicesUnavailable ? undefined : devices.find(device =>
                device.platform === platform
                && device.kind === "physical"
                && device.connection !== "offline");
              const failure = devicesUnavailable ? undefined : failures.find(item => item.platform === platform);
              const chosenState = chosen ? simulatorStatus(chosen) : undefined;

              let status = <StatusDot tone="muted" label="未发现模拟器" />;
              if (devicesUnavailable) {
                status = <StatusDot tone="err" label="设备列表刷新失败，状态未知" />;
              } else if (discovering || (devicesStatus === "loading" && !devices.length)) {
                status = <StatusDot tone="muted" label="正在检测模拟器…" />;
              } else if (candidates.length > 0) {
                status = (
                  <StatusDot
                    tone={!chosen || needsPreparation(chosen) ? "warn" : "ok"}
                    label={candidates.length > 1
                      ? `${candidates.length} 台可用`
                      : chosen ? deviceName(chosen) : `${candidates.length} 台可用`}
                  />
                );
              } else if (blocked.length > 0) {
                status = (
                  <StatusDot
                    tone="warn"
                    label={blockedSimulatorLabel(blocked[0], busyDeviceIds)}
                  />
                );
              } else if (physical) {
                status = <StatusDot tone="warn" label="仅检测到真机" />;
              }

              const guideParts: string[] = [];
              if (devicesUnavailable) {
                guideParts.push("设备列表刷新失败，当前模拟器状态未知，请点击「重新检测设备」");
              } else {
                if (physical) {
                  guideParts.push(`检测到真机 ${deviceName(physical)}，示例运行需要模拟器`);
                }
                if (blocked.length > 0) {
                  guideParts.push(`${blockedSimulatorLabel(blocked[0], busyDeviceIds)}，请先处理设备占用或状态`);
                }
                if (failure) {
                  guideParts.push(
                    `${localizeDeviceReason(failure.message || failure.code)}，请检查 ${RUN_PLATFORM_META[platform].tool}`,
                  );
                }
                guideParts.push(`${RUN_PLATFORM_META[platform].start}，然后点击「重新检测设备」`);
              }

              return (
                <LabPlatformCard
                  key={platform}
                  platform={platform}
                  selected={selected}
                  onSelectedChange={checked => togglePlatform(platform, checked)}
                  disabled={working}
                  installed={installed}
                  status={status}
                >
                  {candidates.length > 1 || (candidates.length > 0 && !chosen) ? (
                    <>
                      <Select
                        aria-label={`${platformLabel(platform)} 模拟器`}
                        value={chosen?.deviceId ?? ""}
                        disabled={working}
                        onChange={event => chooseDevice(platform, event.target.value)}
                      >
                        {!chosen && <option value="" disabled>原模拟器不可用，请重新选择</option>}
                        {candidates.map(device => (
                          <option key={device.deviceId} value={device.deviceId}>
                            {deviceName(device)} · {simulatorStatus(device).label}
                          </option>
                        ))}
                      </Select>
                      {chosen && needsPreparation(chosen) && (
                        <span className="first-run-device-note">{PREPARE_NOTE}</span>
                      )}
                    </>
                  ) : chosen && chosenState ? (
                    <>
                      <div className="first-run-device-line">
                        <span className="first-run-device-name">
                          <Smartphone size={13} strokeWidth={1.75} aria-hidden="true" />
                          <span className="first-run-device-text" title={deviceName(chosen)}>{deviceName(chosen)}</span>
                        </span>
                        <Badge tone={chosenState.tone}>{chosenState.label}</Badge>
                      </div>
                      {needsPreparation(chosen) && (
                        <span className="first-run-device-note">{PREPARE_NOTE}</span>
                      )}
                    </>
                  ) : (
                    <p className="first-run-platform-guide">{guideParts.join("。")}。</p>
                  )}
                </LabPlatformCard>
              );
            })}
          </div>

          {selectedPlatforms.includes("harmony") && (
            <p className="first-run-harmony-note">
              首次使用时，先在模拟器输入框唤起键盘，完成布局选择。Celia Keyboard 可选「Use Basic mode」。
            </p>
          )}

          {installStop && !devicesUnavailable && missingSimulatorPlatforms.length > 0 && (
            <Banner
              tone="warn"
              action={<Button size="sm" onClick={showDevices}>查看设备</Button>}
            >
              {joinPlatformNames(installStop.installed)} 已安装；{stoppedSimulatorSummary(missingSimulatorPlatforms, devices, busyDeviceIds)}。已停止，未提交运行。请处理设备后点击「重新检测设备」。
            </Banner>
          )}
          {unconfirmed ? (
            <Banner tone="err">{unconfirmed}</Banner>
          ) : actionError && (
            <Banner
              tone="err"
              action={<Button size="sm" onClick={showDevices}>查看设备</Button>}
            >
              {actionError}
            </Banner>
          )}

          <div className="first-run-submit">
            {unconfirmed ? (
              <Button variant="primary" onClick={() => navigate("runs", { workspaceId: workspace })}>
                查看运行记录
              </Button>
            ) : <Button
              variant="primary"
              icon={primaryIcon()}
              disabled={!online || working || selectedPlatforms.length === 0 || discovering}
              disabledReason={disabledReason()}
              onClick={() => void handlePrimary()}
            >
              {primaryLabel()}
            </Button>}
          </div>
          {phase && (
            <div className="first-run-stage">
              <LoaderCircle size={14} className="home-send-spinner" aria-hidden="true" />
              <span>{stageText(phase)}</span>
            </div>
          )}
          <p id="first-run-hint" className="first-run-hint" role="status">{hint()}</p>

          <div className="first-run-actions">
            <Button
              variant="ghost"
              icon={<FileText size={15} />}
              disabled={working}
              disabledReason={working ? "正在处理当前操作" : undefined}
              onClick={() => setPreview(true)}
            >
              查看示例报告
            </Button>
            <Button
              variant="ghost"
              icon={<FileCode size={15} />}
              disabled={!online || working}
              disabledReason={!online ? "引擎未连接" : working ? "正在处理当前操作" : undefined}
              onClick={openExampleCase}
            >
              查看示例用例
            </Button>
            <Button
              variant="ghost"
              icon={<FolderPlus size={15} />}
              disabled={!online || working}
              disabledReason={!online ? "引擎未连接" : working ? "正在处理当前操作" : undefined}
              onClick={onCreateWorkspace}
            >
              使用自己的 App
            </Button>
          </div>

          {history.length > 0 && (
            <section className="first-run-recent" aria-label="最近运行">
              <h3>最近运行</h3>
              {history.map(run => {
                const status = runStatus(run.status);
                return (
                  <div className="first-run-evidence" key={run.runId}>
                    <span>{run === lastRun ? "你的上次运行" : "最近异常"}</span>
                    <Badge tone={status.tone}>{status.label}</Badge>
                    {run.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                    {!!run.cleanupErrors?.length && <Badge tone="warn">清理异常</Badge>}
                    <span>{relativeTime(run.createdAt)}</span>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={!online || working}
                      disabledReason={!online ? "引擎未连接" : working ? "正在处理当前操作" : undefined}
                      onClick={() => openRun(run.runId)}
                    >
                      {run === lastRun ? "查看这次运行" : "查看异常运行"}
                    </Button>
                  </div>
                );
              })}
              <p className="first-run-next">
                打开运行详情可查看步骤与截图证据。接入自己的应用后，可在会话里直接描述要验证的目标。
              </p>
            </section>
          )}
        </section>
      </div>
      {preview && (
        <ExampleReport
          onClose={() => setPreview(false)}
          onOpenCase={openExampleCase}
        />
      )}
    </div>
  );
}
