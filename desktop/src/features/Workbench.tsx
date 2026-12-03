import { useState } from "react";
import {
  Apple,
  ArrowRight,
  ArrowUpRight,
  MoreHorizontal,
  Play,
  Plus,
  RadioTower,
  Smartphone,
  TabletSmartphone,
  Wrench,
} from "lucide-react";
import type { Device, Run } from "../generated/protocol";
import { deviceLabel, deviceState } from "../device-state";
import { useStudio } from "../StudioContext";
import {
  Button,
  Dialog,
  EmptyState,
  Menu,
  PageHeader,
  StatusDot,
  StatStrip,
  toast,
  type StatusTone,
} from "../ui";
import { RunLauncher } from "./RunLauncher";
import { Assistant } from "./Assistant";
import "../styles/home.css";

const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" } as const;
const deviceKinds = { simulator: "模拟器", physical: "真机", unknown: "类别待确认" } as const;

function PlatformIcon({ platform }: { platform: Device["platform"] }) {
  const Icon = platform === "ios" ? Apple : platform === "harmony" ? TabletSmartphone : Smartphone;
  return <Icon size={16} strokeWidth={1.75} aria-hidden="true" />;
}

function deviceStatus(device: Device): { tone: StatusTone; label: string } {
  if (device.presence?.status === "absent") return { tone: "muted", label: "离线" };
  if (device.control?.status === "needs_attention") return { tone: "err", label: "出错" };
  const state = deviceState(device);
  if (state.status === "busy") return { tone: "info", label: "运行中" };
  if (state.status === "unprepared" || state.status === "unverified")
    return { tone: "warn", label: "需要准备" };
  return { tone: "ok", label: "空闲" };
}

function runState(run: Run) {
  return run.sealedAt ? run.verdict?.headline ?? run.lifecycle : run.lifecycle;
}

function runResult(run: Run): { tone: StatusTone; label: string } {
  const state = runState(run).toLowerCase();
  if (state === "pass" || state === "passed") return { tone: "ok", label: "通过" };
  if (state === "explored") return { tone: "ok", label: "通过" };
  if (state === "fail" || state === "failed") return { tone: "err", label: "失败" };
  if (state === "flaky") return { tone: "err", label: "失败" };
  if (state === "running") return { tone: "info", label: "运行中" };
  if (state === "cancelled" || state === "canceled") return { tone: "muted", label: "已取消" };
  if (state === "skip" || state === "skipped" || state === "not_run" || state === "not-run")
    return { tone: "muted", label: "跳过" };
  return { tone: "muted", label: "跳过" };
}

function formatWhen(value?: string) {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "—";
  return parsed.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function relativeWhen(value: string, now = Date.now()) {
  const parsed = new Date(value).getTime();
  if (Number.isNaN(parsed)) return "—";
  const seconds = Math.max(0, Math.floor((now - parsed) / 1000));
  if (seconds < 60) return "刚刚";
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`;
  if (seconds < 604800) return `${Math.floor(seconds / 86400)} 天前`;
  return formatWhen(value);
}

function sameLocalDay(value: string, now = new Date()) {
  const parsed = new Date(value);
  return !Number.isNaN(parsed.getTime()) &&
    parsed.getFullYear() === now.getFullYear() &&
    parsed.getMonth() === now.getMonth() &&
    parsed.getDate() === now.getDate();
}

function runTitle(run: Run, versions: ReturnType<typeof useStudio>["versions"]) {
  const version = versions.find((item) => item.definitionHash === run.definitionHash);
  if (version) return version.title;
  if (run.kind === "exploration") return "探索运行";
  if (run.kind === "draft") return "草稿试验";
  if (run.kind === "qualification") return "复跑验证";
  return "版本回归";
}

function runDevices(run: Run, devices: Device[]) {
  const names = run.deviceIds.map((id) =>
    deviceLabel(devices.find((device) => device.deviceId === id), id),
  );
  if (!names.length) return "—";
  return names.slice(0, 2).join("、") + (names.length > 2 ? ` +${names.length - 2}` : "");
}

export function Workbench() {
  const studio = useStudio();
  const {
    workspace,
    devices,
    versions,
    runs,
    online,
    selectedDeviceId,
    setSelectedDeviceId,
    setPage,
    setDialog,
    setExploreDevices,
    setSelectedRun,
    setReport,
    openReport,
  } = studio;
  const [runLauncherOpen, setRunLauncherOpen] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);

  const onlineDevices = devices.filter((device) => device.presence?.status !== "absent");
  const todayRuns = online && workspace
    ? runs.filter((run) => run.workspaceId === workspace && sameLocalDay(run.createdAt))
    : [];
  const completedToday = todayRuns.filter((run) => {
    if (!run.sealedAt) return false;
    const state = runState(run).toLowerCase();
    return ["pass", "passed", "fail", "failed", "flaky"].includes(state);
  });
  const passedToday = completedToday.filter((run) => ["pass", "passed"].includes(runState(run).toLowerCase())).length;
  const runningToday = online && workspace
    ? runs.filter((run) => run.workspaceId === workspace && !run.sealedAt).length
    : "—";
  const recentRuns = runs
    .filter((run) => run.workspaceId === workspace)
    .slice()
    .sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt))
    .slice(0, 5);
  const runBlockedReason = !online ? "引擎未连接" : !workspace ? "先选择工作区" : undefined;
  const exploreBlockedReason = !online ? "引擎未连接" : !workspace ? "先选择工作区" : undefined;
  const moreItems = [
    {
      label: "让 AI 探索",
      onSelect: () => {
        setExploreDevices(selectedDeviceId ? [selectedDeviceId] : []);
        setDialog("explore");
      },
      disabledReason: exploreBlockedReason,
    },
    {
      label: "新建工作区",
      onSelect: () => setDialog("workspace"),
      disabledReason: !online ? "引擎未连接" : undefined,
    },
  ];
  const statItems = [
    { label: "在线设备", value: online ? onlineDevices.length : "—" },
    { label: "今日运行", value: online && workspace ? todayRuns.length : "—" },
    {
      label: "通过率",
      value: online && workspace && completedToday.length
        ? `${Math.round((passedToday / completedToday.length) * 100)}%`
        : "—",
    },
    { label: "进行中", value: runningToday },
  ];

  function openDevicesForAdd() {
    setSelectedDeviceId("");
    setPage("devices");
  }

  function openEntry(action: "run" | "capture" | "manual") {
    if (runBlockedReason) {
      toast(!online ? "引擎未连接，请先重新连接。" : "先选择工作区。", "info");
      return;
    }
    if (action === "run") setRunLauncherOpen(true);
    else if (action === "capture") setPage("network");
    else setManualOpen(true);
  }

  function inspectDevice(deviceId: string) {
    setSelectedDeviceId(deviceId);
    setManualOpen(false);
    setPage("inspect");
  }

  function openRun(run: Run) {
    if (run.sealedAt) {
      void openReport(run.runId);
      return;
    }
    setSelectedRun(run);
    setReport(null);
    setPage("runs");
  }

  return (
    <div className="home">
      <PageHeader
        title="首页"
        description="设备、用例和抓包都从这里开始。"
        actions={
          <Menu
            ariaLabel="更多"
            trigger={
              <>
                <MoreHorizontal size={16} strokeWidth={1.75} />
                <span>更多</span>
              </>
            }
            items={moreItems}
          />
        }
      />

      <Assistant />

      <StatStrip items={statItems} ariaLabel="首页概览" />

      <div className="home-entries" aria-label="开始">
        <button
          type="button"
          className="home-entry"
          title={runBlockedReason}
          onClick={() => openEntry("run")}
        >
          <span className="home-entry-icon">
            <Play size={18} strokeWidth={1.75} aria-hidden="true" />
          </span>
          <span className="home-entry-copy">
            <strong>跑用例</strong>
            <span>选用例和设备，开始一次运行。</span>
          </span>
          <ArrowUpRight className="home-entry-arrow" size={16} strokeWidth={1.75} aria-hidden="true" />
        </button>
        <button
          type="button"
          className="home-entry"
          title={runBlockedReason}
          onClick={() => openEntry("capture")}
        >
          <span className="home-entry-icon">
            <RadioTower size={18} strokeWidth={1.75} aria-hidden="true" />
          </span>
          <span className="home-entry-copy">
            <strong>抓包</strong>
            <span>查看手机或电脑的请求，改 Mock。</span>
          </span>
          <ArrowUpRight className="home-entry-arrow" size={16} strokeWidth={1.75} aria-hidden="true" />
        </button>
        <button
          type="button"
          className="home-entry"
          title={runBlockedReason}
          onClick={() => openEntry("manual")}
        >
          <span className="home-entry-icon">
            <Wrench size={18} strokeWidth={1.75} aria-hidden="true" />
          </span>
          <span className="home-entry-copy">
            <strong>手工调试</strong>
            <span>选一台设备，在检查器里查看和操作。</span>
          </span>
          <ArrowUpRight className="home-entry-arrow" size={16} strokeWidth={1.75} aria-hidden="true" />
        </button>
      </div>

      <div className="home-grid">
        <section className="home-section" aria-labelledby="home-devices-title">
          <div className="home-section-head">
            <h2 id="home-devices-title">我的设备</h2>
            <Button
              variant="ghost"
              size="sm"
              className="home-section-all"
              onClick={() => setPage("devices")}
            >
              全部
              <ArrowRight size={16} strokeWidth={1.75} aria-hidden="true" />
            </Button>
          </div>
          {!online ? (
            <p className="home-offline-note">引擎连接后显示</p>
          ) : !workspace ? (
            <EmptyState
              icon={<Smartphone size={32} strokeWidth={1.75} />}
              title="还没有工作区"
              description="新建工作区后开始运行和调试。"
              action={
                <Button size="sm" onClick={() => setDialog("workspace")}>
                  新建工作区
                </Button>
              }
            />
          ) : (
            <div className="home-devices">
              {onlineDevices.map((device) => {
                const status = deviceStatus(device);
                return (
                  <article
                    className="home-device"
                    key={device.deviceId}
                    title={`${platformNames[device.platform]} · ${deviceKinds[device.kind]} · ${status.label}`}
                  >
                    <span className="home-device-icon">
                      <PlatformIcon platform={device.platform} />
                    </span>
                    <span className="home-device-copy">
                      <strong title={deviceLabel(device)}>{deviceLabel(device)}</strong>
                      <small>
                        {platformNames[device.platform]} · {deviceKinds[device.kind]}
                      </small>
                    </span>
                    <StatusDot tone={status.tone} label={status.label} title={status.label} />
                  </article>
                );
              })}
              {!onlineDevices.length && (
                <div className="home-devices-empty">
                  <EmptyState
                    icon={<Smartphone size={32} strokeWidth={1.75} />}
                    title="还没有设备"
                    description="用 USB 连上手机或启动模拟器后，会出现在这里。"
                    action={
                      <Button size="sm" icon={<Plus size={16} strokeWidth={1.75} />} onClick={openDevicesForAdd}>
                        添加设备
                      </Button>
                    }
                  />
                </div>
              )}
              {!!onlineDevices.length && (
                <button type="button" className="home-device-add" onClick={openDevicesForAdd}>
                  <Plus size={16} strokeWidth={1.75} aria-hidden="true" />
                  <span>添加设备</span>
                </button>
              )}
            </div>
          )}
        </section>

        <section className="home-section" aria-labelledby="home-runs-title">
          <div className="home-section-head">
            <h2 id="home-runs-title">最近运行</h2>
            <Button
              variant="ghost"
              size="sm"
              className="home-section-all"
              onClick={() => setPage("runs")}
            >
              全部
              <ArrowRight size={16} strokeWidth={1.75} aria-hidden="true" />
            </Button>
          </div>
          {!online ? (
            <p className="home-offline-note">引擎连接后显示</p>
          ) : !workspace ? (
            <EmptyState
              icon={<Play size={32} strokeWidth={1.75} />}
              title="还没有工作区"
              description="新建工作区后开始运行和调试。"
              action={
                <Button size="sm" onClick={() => setDialog("workspace")}>
                  新建工作区
                </Button>
              }
            />
          ) : recentRuns.length ? (
            <div className="home-run-list">
              {recentRuns.map((run) => {
                const result = runResult(run);
                const title = runTitle(run, versions);
                const deviceNames = runDevices(run, devices);
                return (
                  <button
                    type="button"
                    className="home-run-row"
                    key={run.runId}
                    onClick={() => openRun(run)}
                  >
                    <StatusDot tone={result.tone} label={result.label} />
                    <span className="home-run-title" title={title}>
                      {title}
                    </span>
                    <span className="home-run-device" title={deviceNames}>
                      {deviceNames}
                    </span>
                    <time
                      className="home-num home-run-time"
                      dateTime={run.createdAt}
                      title={formatWhen(run.createdAt)}
                    >
                      {relativeWhen(run.createdAt)}
                    </time>
                  </button>
                );
              })}
            </div>
          ) : (
            <EmptyState
              icon={<Play size={32} strokeWidth={1.75} />}
              title="还没有运行"
              description="跑一次用例后，结果会出现在这里。"
              action={
                <Button size="sm" onClick={() => setRunLauncherOpen(true)}>
                  开始一次运行
                </Button>
              }
            />
          )}
        </section>
      </div>

      <RunLauncher open={runLauncherOpen} onClose={() => setRunLauncherOpen(false)} />

      <Dialog
        open={manualOpen}
        onClose={() => setManualOpen(false)}
        title="选择设备"
        footer={
          <Button variant="ghost" onClick={() => setManualOpen(false)}>
            取消
          </Button>
        }
      >
        {onlineDevices.length ? (
          <div className="home-manual-list">
            {onlineDevices.map((device) => {
              const status = deviceStatus(device);
              return (
                <button
                  type="button"
                  className="home-manual-choice"
                  key={device.deviceId}
                  onClick={() => inspectDevice(device.deviceId)}
                >
                  <span className="home-manual-icon">
                    <PlatformIcon platform={device.platform} />
                  </span>
                  <span className="home-manual-copy">
                    <strong>{deviceLabel(device)}</strong>
                    <small>
                      {platformNames[device.platform]} · {deviceKinds[device.kind]}
                    </small>
                  </span>
                  <StatusDot tone={status.tone} label={status.label} />
                </button>
              );
            })}
          </div>
        ) : (
          <EmptyState
            icon={<Smartphone size={32} strokeWidth={1.75} />}
            title="还没有设备"
            description="接入设备后，就能在检查器里查看和操作。"
            action={
              <Button
                size="sm"
                onClick={() => {
                  setManualOpen(false);
                  openDevicesForAdd();
                }}
              >
                添加设备
              </Button>
            }
          />
        )}
      </Dialog>
    </div>
  );
}
