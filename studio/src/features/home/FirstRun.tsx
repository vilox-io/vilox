import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  Download,
  FileText,
  FolderPlus,
  LoaderCircle,
  MessageSquare,
  Play,
  RefreshCw,
  Smartphone,
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import { deviceName, deviceStatus, platformLabel } from "../../device-display";
import { localizeDeviceReason } from "../../device-state";
import type { MethodResult } from "../../generated/protocol";
import { isRunActive, runNeedsAttention } from "../../run-submission";
import {
  relativeTime,
  runStatus,
  type DeviceView,
  type Platform,
  type RunSummary,
} from "../../studio-state";
import { Badge, Banner, Button, PageHeader, Select, StatusDot } from "../../ui";
import { caseApi } from "../cases/api";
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
    const candidates = selectableSimulators(devices, platform, busyDeviceIds);
    const selectedId = current[platform];
    if (selectedId && candidates.some(device => device.deviceId === selectedId)) continue;
    const preferred = preferredSimulator(candidates);
    if (preferred) {
      next ??= { ...current };
      next[platform] = preferred.deviceId;
    } else if (selectedId) {
      next ??= { ...current };
      delete next[platform];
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

export function FirstRun({ exampleCase, onOpenChat, onCreateWorkspace, onBack }: FirstRunProps) {
  const {
    workspace,
    workspaceInfo,
    online,
    busy: studioBusy,
    setError: setStudioError,
    devices,
    devicesStatus,
    deviceFailures,
    refreshDevices,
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
    return candidates.find(device => device.deviceId === selectedId) ?? preferredSimulator(candidates);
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
      if (installStop) {
        return `${joinPlatformNames(missingSimulatorPlatforms)} 模拟器尚未启动，安装完成后已停止，未提交运行。请启动后点击「重新检测设备」。`;
      }
      return `${joinPlatformNames(missingSimulatorPlatforms)} 模拟器尚未启动，请先启动对应模拟器，再点击「重新检测设备」。`;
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

  async function prepareAndRun(targets: SelectedTarget[]) {
    if (!online || targets.length === 0) return;
    const sourceWorkspace = workspace;
    setActionError("");
    setInstallStop(undefined);
    setStudioError("");
    const needsWork = targets.filter(target => needsPreparation(target.device));
    let stage: "preparing" | "starting" = needsWork.length > 0 ? "preparing" : "starting";
    try {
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
          setActionError(failures.join("；"));
          return;
        }
      }
      if (!stillActive(sourceWorkspace)) return;
      stage = "starting";
      setPhase({ kind: "starting", count: targets.length });
      const run = await caseApi.runStart(
        sourceWorkspace,
        exampleCase,
        targets.map(target => target.device.deviceId),
      );
      if (!run?.runId) throw new Error("引擎未返回运行编号");
      if (stillActive(sourceWorkspace)) openRun(run.runId);
    } catch (reason) {
      if (!stillActive(sourceWorkspace)) return;
      setActionError(stage === "preparing"
        ? messageOf(reason)
        : `启动示例失败，${localizeDeviceReason(messageOf(reason))}`);
    } finally {
      if (mounted.current) setPhase(undefined);
    }
  }

  async function handlePrimary() {
    if (!online || working || selectedPlatforms.length === 0 || discovering) return;
    const sourceWorkspace = workspace;
    setActionError("");
    setInstallStop(undefined);
    if (missingSelected.length > 0) {
      const missing = missingSelected;
      const selected = selectedPlatforms;
      setStudioError("");
      setPhase({ kind: "installing", platforms: missing });
      try {
        const result = await installLab(missing, sourceWorkspace);
        if (!result || !stillActive(sourceWorkspace)) return;
        if (result.workspace.workspaceId !== sourceWorkspace) {
          navigate("overview", { workspaceId: result.workspace.workspaceId });
          return;
        }
        const latestDevices = await refreshDevices();
        if (!stillActive(sourceWorkspace) || !latestDevices) return;
        const nextBusyIds = busyDeviceSet(runs);
        const nextChoices = reconcileChoices(deviceChoices, latestDevices, nextBusyIds);
        setDeviceChoices(nextChoices);
        const absent = selected.filter(platform =>
          selectableSimulators(latestDevices, platform, nextBusyIds).length === 0);
        if (absent.length > 0) {
          setInstallStop({ installed: missing, simulators: absent });
          return;
        }
        const targets = selected.flatMap(platform => {
          const candidates = selectableSimulators(latestDevices, platform, nextBusyIds);
          const chosen = candidates.find(device => device.deviceId === nextChoices[platform])
            ?? preferredSimulator(candidates);
          return chosen ? [{ platform, device: chosen }] : [];
        });
        if (targets.length !== selected.length) {
          setInstallStop({
            installed: missing,
            simulators: selected.filter(platform =>
              !targets.some(target => target.platform === platform)),
          });
          return;
        }
        await prepareAndRun(targets);
      } catch (reason) {
        if (stillActive(sourceWorkspace)) {
          setActionError(`安装或运行失败，${localizeDeviceReason(messageOf(reason))}`);
        }
      } finally {
        if (mounted.current) setPhase(undefined);
      }
      return;
    }
    if (devicesStatus === "error" || missingSimulatorPlatforms.length > 0) {
      await recheckDevices();
      return;
    }
    if (readyTargets.length !== selectedPlatforms.length) return;
    await prepareAndRun(readyTargets);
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
                    tone={chosen && needsPreparation(chosen) ? "warn" : "ok"}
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
                  {candidates.length > 1 ? (
                    <>
                      <Select
                        aria-label={`${platformLabel(platform)} 模拟器`}
                        value={chosen?.deviceId ?? ""}
                        disabled={working}
                        onChange={event => chooseDevice(platform, event.target.value)}
                      >
                        {candidates.map(device => (
                          <option key={device.deviceId} value={device.deviceId}>
                            {deviceName(device)} · {simulatorStatus(device).label}
                          </option>
                        ))}
                      </Select>
                      {chosen && needsPreparation(chosen) && (
                        <span className="first-run-device-note">运行前会自动准备执行器。</span>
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
                        <span className="first-run-device-note">运行前会自动准备执行器。</span>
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
              {joinPlatformNames(installStop.installed)} 已安装；{joinPlatformNames(missingSimulatorPlatforms)} 模拟器尚未启动，已停止，未提交运行。启动后点击「重新检测设备」。
            </Banner>
          )}
          {actionError && <Banner tone="err">{actionError}</Banner>}

          <div className="first-run-submit">
            <Button
              variant="primary"
              icon={primaryIcon()}
              disabled={!online || working || selectedPlatforms.length === 0 || discovering}
              disabledReason={disabledReason()}
              onClick={() => void handlePrimary()}
            >
              {primaryLabel()}
            </Button>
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
            </section>
          )}
        </section>
      </div>
      {preview && <ExampleReport onClose={() => setPreview(false)} />}
    </div>
  );
}
