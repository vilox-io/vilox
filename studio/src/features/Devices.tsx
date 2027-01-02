import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { ResizeHandle, usePanelResize } from "../resizable";
import {
  Apple,
  ArrowLeft,
  Bot,
  Cable,
  Camera,
  CirclePlay,
  Copy,
  CornerDownLeft,
  Ellipsis,
  FolderOpen,
  Hexagon,
  House,
  Keyboard,
  Plus,
  RefreshCw,
  ScanSearch,
  ShieldCheck,
  Smartphone,
  Square,
  Wifi,
} from "lucide-react";
import {
  actOnDevice,
  observeDevice,
  prepareDevice,
  renameDevice,
} from "./device/contracts";
import {
  applyCaseRecordingEvent,
  discardCaseRecording,
  startCaseRecording,
  stopCaseRecording,
  useCaseRecordings,
  type CaseRecordingSession,
} from "../recording-client";
import { StudioError } from "../bridge";
import type { DeviceView, Platform } from "../studio-state";
import { useStudio } from "../StudioContext";
import { deviceErrorMessage, localizeDeviceReason } from "../device-state";
import { canvasPoint } from "../geometry";
import { AppManagement } from "./AppManagement";
import {
  InspectorElementTree,
  InspectorOverlay,
  InspectorProperties,
  ancestorIds,
  hitTestNode,
  inspectorNodes,
  type InspectionSnapshot,
} from "./Inspector";
import { LogPanel } from "./device/LogPanel";
import { HarmonySigning } from "./device/HarmonySigning";
import { DeviceGroups } from "./device/DeviceGroups";
import { PrepareFailure } from "./device/PrepareFailure";
import { applicationsForDevice, type DeviceApplication } from "./device/app-context";
import {
  diagnosePrepare,
  shouldOpenHarmonySigning,
  type PrepareDiagnostic,
} from "./device/prepare-diagnostic";
import { captureCALabel, connectionLabel, deviceKindLabel, deviceStatus, platformLabel } from "../device-display";
import { captureCA } from "./mock/rpc";
import { WirelessConnection } from "./WirelessConnection";
import { Preview, type PreviewSize } from "../Preview";
import {
  copyImageBlobToClipboard,
  downloadBlob,
  imageSrcToPngBlob,
  screenshotFilename,
} from "../screenshot-actions";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Menu,
  PageHeader,
  Select,
  StatusDot,
  Tabs,
  toast,
} from "../ui";
import "../styles/devices.css";

type Panel = "inspect" | "logs" | "apps";
type DeviceDetails = "overview" | "logs" | "apps";
type AddTab = "usb" | "wireless";

const platformIcons = { android: Bot, ios: Apple, harmony: Hexagon };

// 三端桌面 launcher 包名前缀。observe 返回的 appId 落进这些前缀时,
// 前台是系统桌面,元素检查没有应用界面可看。
const LAUNCHER_APP_PREFIXES: Array<[Platform, string[]]> = [
  ["android", [
    "com.android.launcher",
    "com.google.android.apps.nexuslauncher",
    "com.miui.home",
    "com.huawei.android.launcher",
    "com.oppo.launcher",
    "com.vivo.launcher",
    "com.samsung.launcher",
    "com.sec.android.app.launcher",
    "com.bbk.launcher",
  ]],
  ["harmony", ["com.ohos.sceneboard"]],
  ["ios", ["com.apple.springboard"]],
];

function launcherMatch(appId: string, platform: Platform | "") {
  const id = appId.trim();
  if (!id) return false;
  return LAUNCHER_APP_PREFIXES.some(([target, prefixes]) =>
    (!platform || platform === target) && prefixes.some(prefix => id.startsWith(prefix)),
  );
}

const toolItems = [
  { id: "logs", label: "日志" },
  { id: "apps", label: "App" },
];

const panelItems = [{ id: "inspect", label: "元素检查" }, ...toolItems];
const detailItems = [{ id: "overview", label: "概览" }, ...toolItems];

function useMediaQuery(query: string) {
  const [matches, setMatches] = useState(() => window.matchMedia(query).matches);

  useEffect(() => {
    const media = window.matchMedia(query);
    const update = () => setMatches(media.matches);
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [query]);

  return matches;
}

function deviceLabel(device?: DeviceView, deviceId = device?.deviceId ?? "") {
  if (!device) return deviceId.slice(-8);
  return device.name?.trim() || `${platformLabel(device.platform)} · ${deviceKindLabel(device.kind)} · ${device.deviceId.slice(-8)}`;
}

function deviceOccupiedText(device: DeviceView & { occupiedCase?: string; occupiedRun?: string }) {
  const caseId = device.occupiedCase?.trim();
  const runId = device.occupiedRun?.trim();
  if (caseId && runId) return `${caseId}（${runId.slice(0, 8)}）`;
  if (caseId) return caseId;
  if (runId) return runId.slice(0, 8);
  return device.occupiedBy ? `由 ${device.occupiedBy} 占用` : "未占用";
}

function androidTransportState(message: string) {
  const text = message.toLowerCase();
  if (text.includes("unauthorized")) return "unauthorized";
  if (text.includes("offline")) return "offline";
  return "";
}

function imageDimensions(source: string): Promise<{ width: number; height: number }> {
  return new Promise(resolve => {
    const image = new Image();
    image.onload = () => resolve({ width: image.naturalWidth, height: image.naturalHeight });
    image.onerror = () => resolve({ width: 0, height: 0 });
    image.src = source;
  });
}

function screenshotSource(base64: string) {
  if (!base64) return "";
  return base64.startsWith("data:") ? base64 : "data:image/jpeg;base64," + base64;
}

function timestamp() {
  return new Date().toLocaleTimeString("zh-CN", { hour12: false });
}

function formatCaptureTime(value: string) {
  const time = new Date(value);
  if (!Number.isFinite(time.getTime())) return value || "未知时间";
  return time.toLocaleTimeString("zh-CN", { hour12: false });
}

function PlatformIcon({ device }: { device: DeviceView }) {
  const Icon = platformIcons[device.platform];
  return <Icon size={17} strokeWidth={1.75} aria-hidden="true" />;
}

interface DevicesPageProps {
  initialDeviceId?: string;
  onReturnToRun?: () => void;
}

export function DevicesPage({ initialDeviceId = "", onReturnToRun }: DevicesPageProps) {
  const {
    workspace,
    workspaceInfo,
    devices,
    deviceFailures,
    online,
    connection,
    refreshDevices,
    reconnect,
    navigate,
    subscribeEngineEvents,
  } = useStudio();
  const compactLayout = useMediaQuery("(max-width: 1180px)");
  const leftPanel = usePanelResize({
    storageKey: "vilox:panel:devices:left",
    defaultWidth: 240,
    min: 180,
    max: 340,
    snapBelow: 132,
    collapsedWidth: 60,
  });
  const rightPanel = usePanelResize({
    storageKey: "vilox:panel:devices:right:v3",
    defaultWidth: 420,
    min: 320,
    max: 520,
    side: "right",
  });
  const visibleDevices = online ? devices : [];
  const [platform, setPlatform] = useState<Platform | "">("");
  const listedDevices = useMemo(
    () => platform ? visibleDevices.filter(device => device.platform === platform) : visibleDevices,
    [platform, visibleDevices],
  );
  // offline/unauthorized 的 adb transport 仍会被平台枚举出来,如实列为降级行,
  // 不升格为平台级错误。failure 的 message 是 adb get-state 原文（含状态名）。
  const degradedRows = useMemo(() => {
    return deviceFailures
      .filter(failure => failure.debugTarget && androidTransportState(failure.message))
      .map(failure => ({ failure, transportState: androidTransportState(failure.message) }));
  }, [deviceFailures]);
  // 平台级横幅只保留给渠道整体失败（adb 本身失败等），单台 transport
  // 的问题不再冒充「平台读取失败」。
  const discoveryNotices = useMemo(() => {
    const degraded = new Set(degradedRows.map(row => row.failure));
    const byPlatform = new Map<Platform, { message: string; reason: string }>();
    for (const failure of deviceFailures) {
      if (degraded.has(failure)) continue;
      if (visibleDevices.some(device => device.platform === failure.platform)) continue;
      const message = failure.message || failure.code;
      const localizedMessage = localizeDeviceReason(message);
      const reason = localizedMessage !== message ? localizedMessage : localizeDeviceReason(failure.code);
      const existing = byPlatform.get(failure.platform);
      if (!existing || (!existing.reason && reason)) {
        byPlatform.set(failure.platform, {
          message,
          reason,
        });
      }
    }
    return [...byPlatform.entries()].map(([platform, failure]) => ({ platform, ...failure }));
  }, [deviceFailures, degradedRows, visibleDevices]);
  const [selectedId, setSelectedId] = useState(initialDeviceId);
  const [panel, setPanel] = useState<Panel>("inspect");
  const [drawer, setDrawer] = useState<DeviceDetails | "inspection">();
  const dock = useRef<HTMLElement>(null);
  // 检查模式是显式开关,默认关闭:开着时屏幕点击用于选中控件,
  // 关闭时屏幕永远是直接操控设备,与面板是否展示无关。
  const [inspectMode, setInspectMode] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [addTab, setAddTab] = useState<AddTab>("usb");
  const [connecting, setConnecting] = useState(false);
  const [renameId, setRenameId] = useState("");
  const [renaming, setRenaming] = useState(false);
  const [renameValue, setRenameValue] = useState("");
  const [renameError, setRenameError] = useState("");
  const [preparingId, setPreparingId] = useState("");
  const [prepareError, setPrepareError] = useState<{
    deviceId: string;
    message: string;
    diagnostic: PrepareDiagnostic;
  }>();
  const [groupsOpen, setGroupsOpen] = useState(false);
  const [harmonySigning, setHarmonySigning] = useState<
    { mode: "executor" } | { mode: "app"; bundleId: string; applicationKey: string }
  >();
  const [caBusy, setCaBusy] = useState(false);
  const [caError, setCAError] = useState("");
  const [recordingAction, setRecordingAction] = useState<"" | "start" | "stop">("");
  const [recordingTargetOpen, setRecordingTargetOpen] = useState(false);
  const [frameRevision, setFrameRevision] = useState(0);
  const [frameBusy, setFrameBusy] = useState(false);
  const [frameError, setFrameError] = useState("");
  const [captureBusy, setCaptureBusy] = useState(false);
  const [preview, setPreview] = useState<PreviewSize>();
  const previewCaptureRef = useRef<(() => Promise<Blob | null>) | undefined>(undefined);
  const [inspection, setInspection] = useState<InspectionSnapshot>();
  const [inspectionBusy, setInspectionBusy] = useState(false);
  const [inspectionError, setInspectionError] = useState("");
  const [inspectionErrorCode, setInspectionErrorCode] = useState("");
  const [selectedNodeId, setSelectedNodeId] = useState("");
  const [treeQuery, setTreeQuery] = useState("");
  const [expandedIds, setExpandedIds] = useState<Set<string>>(new Set());
  const [text, setText] = useState("");
  const stage = useRef<HTMLDivElement>(null);
  const initialSelection = useRef(initialDeviceId);
  const mounted = useRef(true);
  const ownedRecordings = useRef(new Map<string, string>());
  const recordingBusy = recordingAction !== "";

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      const owned = [...ownedRecordings.current];
      ownedRecordings.current.clear();
      for (const [recordingId, workspaceId] of owned) {
        discardCaseRecording(workspaceId, recordingId);
      }
    };
  }, []);

  useEffect(() => {
    return subscribeEngineEvents(applyCaseRecordingEvent);
  }, [subscribeEngineEvents]);

  useEffect(() => {
    initialSelection.current = initialDeviceId;
    setPlatform("");
    setSelectedId(initialDeviceId);
  }, [initialDeviceId]);

  useEffect(() => {
    if (!compactLayout && drawer && drawer !== "overview") setDrawer(undefined);
  }, [compactLayout, drawer]);

  useEffect(() => {
    if (!listedDevices.length) {
      if (!initialSelection.current) setSelectedId("");
      return;
    }
    if (initialSelection.current) {
      if (visibleDevices.some(device => device.deviceId === initialSelection.current)) {
        setSelectedId(initialSelection.current);
        initialSelection.current = "";
        return;
      }
      initialSelection.current = "";
    }
    if (selectedId && listedDevices.some(device => device.deviceId === selectedId)) return;
    setSelectedId(listedDevices[0].deviceId);
  }, [initialDeviceId, selectedId, visibleDevices, listedDevices]);

  const selected = listedDevices.find(device => device.deviceId === selectedId);
  const renameReason = renameId !== selected?.deviceId ? "设备已切换，请重新选择"
    : !renameValue.trim() ? "名称不能为空。" : undefined;
  const recordings = useCaseRecordings();
  const activeRecording = selected
    ? recordings.find(item => item.workspaceId === workspace && item.deviceId === selected.deviceId)
    : undefined;
  const deviceApplications = useMemo(
    () => selected ? applicationsForDevice(workspaceInfo, selected) : [],
    [selected, workspaceInfo],
  );
  const harmonyApplications = useMemo(
    () => selected?.platform === "harmony" && selected.kind === "physical"
      ? deviceApplications
      : [],
    [deviceApplications, selected],
  );
  const activeHarmonySigningApp = harmonySigning?.mode === "app"
    ? harmonyApplications.find(app =>
        app.key === harmonySigning.applicationKey && app.packageId === harmonySigning.bundleId)
    : undefined;
  const state = selected ? deviceStatus(selected) : undefined;
  const needsPrepare = selected?.state === "needsPrepare";
  // Scope asynchronous UI work to one visit, including A → B → A.
  // Recording ownership stays with the page across those visits.
  const view = useMemo(() => ({ active: false }), [workspace, selected?.deviceId]);
  const inspecting = inspectMode;
  const snapshot = inspecting ? inspection : undefined;
  const screenSize = snapshot?.width && snapshot.height ? snapshot : preview;
  const preparingTarget = selected && preparingId === selected.deviceId;
  const captureHintId = useId();
  const hasFrame = inspecting ? inspection?.image : preview?.width && preview.height;
  const captureReason = !selected ? "先选择设备"
    : preparingTarget ? "设备正在准备"
    : captureBusy ? "正在处理截图"
    : !hasFrame ? "等待画面就绪" : undefined;
  const canAct = !!selected && online && !frameBusy && !inspectionBusy && !preparingId &&
    (inspecting
      ? snapshot?.source === "live" && !snapshot.stale && !!snapshot.width && !!snapshot.height
      : preview?.ready === true);
  const inspectionNodes = useMemo(
    () => inspection ? inspectorNodes(inspection.tree) : [],
    [inspection],
  );
  const selectedNode = inspectionNodes.find(node => node.nodeId === selectedNodeId) ?? null;
  const searching = treeQuery.trim().length > 0;
  const filteredNodes = useMemo(() => {
    const query = treeQuery.trim().toLowerCase();
    if (!query) return inspectionNodes;
    return inspectionNodes.filter(node =>
      [node.id, node.text, node.class, node.label, node.nodeId]
        .some(value => value?.toLowerCase().includes(query)),
    );
  }, [inspectionNodes, treeQuery]);

  // 选中一个控件时展开它的全部祖先,保证在分层树里可见并能滚动到位。
  useEffect(() => {
    if (!selectedNodeId || !inspection) return;
    const ancestors = ancestorIds(inspection.tree, selectedNodeId);
    if (!ancestors.length) return;
    setExpandedIds(previous => {
      if (ancestors.every(id => previous.has(id))) return previous;
      const next = new Set(previous);
      ancestors.forEach(id => next.add(id));
      return next;
    });
  }, [selectedNodeId, inspection]);

  function toggleTreeNode(nodeId: string) {
    setExpandedIds(previous => {
      const next = new Set(previous);
      if (next.has(nodeId)) next.delete(nodeId);
      else next.add(nodeId);
      return next;
    });
  }

  function selectNode(nodeId: string) {
    setSelectedNodeId(nodeId);
  }

  // 画面上的点击换算成控件树坐标后,命中最深层控件并选中。
  function inspectAt(clientX: number, clientY: number) {
    if (!inspection) return;
    const image = stage.current?.querySelector<HTMLImageElement>(".device-inspect-image");
    if (!image) return;
    const point = canvasPoint(clientX, clientY, image.getBoundingClientRect(),
      [inspection.width, inspection.height], inspection.physicalSize);
    if (!point) return;
    const hit = hitTestNode(inspection.tree, point.x, point.y);
    if (hit) selectNode(hit.nodeId);
  }

  useLayoutEffect(() => {
    view.active = true;
    setPreparingId("");
    setFrameBusy(false);
    setInspectionBusy(false);
    setText("");
    setInspectMode(false);
    setInspection(undefined);
    setSelectedNodeId("");
    setInspectionError("");
    setInspectionErrorCode("");
    setTreeQuery("");
    setPrepareError(undefined);
    setFrameError("");
    setPreview(undefined);
    setRecordingTargetOpen(false);
    setHarmonySigning(undefined);
    return () => { view.active = false; };
  }, [view]);

  // Esc 退出检查模式并立即恢复直接操控;输入框里按 Esc 不抢占文本编辑。
  useEffect(() => {
    if (!inspectMode) return;
    const exitOnEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, textarea, [contenteditable=true]")) return;
      setInspectMode(false);
    };
    window.addEventListener("keydown", exitOnEscape);
    return () => window.removeEventListener("keydown", exitOnEscape);
  }, [inspectMode]);

  useEffect(() => {
    if (!inspecting || !selected || inspection || inspectionBusy || preparingId || frameBusy || inspectionError ||
        state?.label === "需要准备" || state?.label === "出错") return;
    void inspectTree();
  }, [inspecting, view, state?.label, preparingId, frameBusy]);

  async function inspectTree() {
    if (!view.active || !selected || !online || inspectionBusy || preparingId || frameBusy) return;
    const deviceId = selected.deviceId;
    setInspectionBusy(true);
    setInspectionError("");
    setInspectionErrorCode("");
    try {
      const observation = await observeDevice(workspace, deviceId);
      if (!view.active) return;
      const source = screenshotSource(observation.screenshot ?? "");
      const dimensions = source ? await imageDimensions(source) : { width: 0, height: 0 };
      if (!view.active) return;
      const { width, height } = dimensions;
      const tree = observation.tree ?? [];
      setSelectedNodeId("");
      setInspection({
        appId: observation.appId,
        tree,
        treeComplete: observation.treeComplete,
        physicalSize: observation.physicalSize ?? [width, height],
        width,
        height,
        image: width && height ? source : undefined,
        capturedAt: observation.capturedAt ?? timestamp(),
        source: observation.source,
        stale: observation.stale,
        observationId: observation.observationId,
        runId: observation.runId,
        casePath: observation.casePath,
        caseId: observation.caseId,
      });
      // 默认展开前两层容器,更深的层级折叠,避免大控件树一次铺开。
      const initial = new Set<string>();
      const openToDepth = (nodes: typeof tree, depth: number) => {
        if (depth > 2) return;
        for (const node of nodes) {
          if ((node.children ?? []).length) {
            initial.add(node.nodeId);
            openToDepth(node.children ?? [], depth + 1);
          }
        }
      };
      openToDepth(tree, 0);
      setExpandedIds(initial);
    } catch (reason) {
      if (view.active) {
        setInspectionErrorCode(reason instanceof StudioError ? reason.code : "");
        setInspectionError(deviceErrorMessage(reason, selected, "界面树读取失败。"));
      }
    } finally {
      if (view.active) setInspectionBusy(false);
    }
  }

  async function performPrepare() {
    if (!view.active || !selected || !online || preparingId || frameBusy || inspectionBusy) return;
    const deviceId = selected.deviceId;
    setPreparingId(deviceId);
    setPrepareError(undefined);
    try {
      const result = await prepareDevice(workspace, deviceId);
      if (!view.active) return;
      const outcome = result && typeof result === "object"
        ? result as { ok?: boolean; reason?: string }
        : undefined;
      if (outcome?.ok !== true) {
        const reason = outcome?.reason?.trim() || "PREPARE_FAILED";
        const code = reason.split(":", 1)[0].trim().toUpperCase();
        if (selected.platform === "harmony" && selected.kind === "physical"
          && shouldOpenHarmonySigning(code)) {
          setHarmonySigning({ mode: "executor" });
        }
        throw new StudioError(code, reason);
      }
      await refreshDevices();
      if (!view.active) return;
      setInspection(undefined);
      setSelectedNodeId("");
      setInspectionError("");
      setFrameRevision(value => value + 1);
      toast("设备已准备", "ok");
    } catch (reason) {
      if (!view.active) return;
      setPrepareError({
        deviceId,
        message: deviceErrorMessage(reason, selected, "准备失败。"),
        diagnostic: diagnosePrepare(reason, selected),
      });
    } finally {
      if (view.active) setPreparingId("");
    }
  }

  function recordingReason() {
    if (!selected) return "先选择设备";
    if (!online) return "等待 Engine 连接";
    if (activeRecording) return activeRecording.stopping || recordingBusy ? "正在结束录制" : undefined;
    if (preparingTarget) return "设备正在准备";
    if (!workspace) return "先选择应用";
    if (!deviceApplications.length) return "当前应用未配置适用于这台设备的包名";
    if (recordingBusy) return "正在开始录制";
  }

  async function beginRecording() {
    if (!selected || recordingReason()) return;
    if (activeRecording) {
      if (!activeRecording.stopping) await stopRecording(activeRecording);
      return;
    }
    if (deviceApplications.length > 1) {
      setRecordingTargetOpen(true);
      return;
    }
    await startRecordingFor(deviceApplications[0]);
  }

  async function startRecordingFor(app: DeviceApplication) {
    if (!selected || !app || activeRecording || recordingReason()) return;
    const targetWorkspace = workspace;
    const targetDeviceId = selected.deviceId;
    setRecordingAction("start");
    setFrameError("");
    try {
      const result = await startCaseRecording(targetWorkspace, {
        deviceId: targetDeviceId,
        ...(app.appId ? { appId: app.appId } : {}),
      });
      if (!mounted.current) {
        discardCaseRecording(targetWorkspace, result.recordingId);
        return;
      }
      ownedRecordings.current.set(result.recordingId, targetWorkspace);
      setRecordingTargetOpen(false);
      toast("录制已开始", "ok");
    } catch (reason) {
      if (mounted.current) {
        setRecordingTargetOpen(false);
        setFrameError(reason instanceof Error
          ? localizeDeviceReason(reason.message) || "无法开始录制。"
          : "无法开始录制。");
      }
    } finally {
      if (mounted.current) setRecordingAction("");
    }
  }

  async function stopRecording(recording: CaseRecordingSession) {
    if (recordingBusy || recording.stopping) return;
    setRecordingAction("stop");
    setFrameError("");
    try {
      const result = await stopCaseRecording(recording.workspaceId, recording.recordingId, "save");
      ownedRecordings.current.delete(recording.recordingId);
      if (!mounted.current) return;
      if (result.skipped.length) {
        toast(`${result.skipped.length} 个操作未录成代码：${result.skipped.map(item => `${item.action}（${item.reason}）`).join("、")}`, "info");
      } else if (result.saved) {
        toast(`录制已保存到 ${result.path}`, "ok");
      } else {
        toast("录制已结束，没有新增操作", "info");
      }
    } catch (reason) {
      if (mounted.current) {
        setFrameError(reason instanceof Error
          ? localizeDeviceReason(reason.message) || "结束录制失败。"
          : "结束录制失败。");
      }
    } finally {
      if (mounted.current) setRecordingAction("");
    }
  }

  async function installCA() {
    if (!selected || !online || !workspace || caBusy) return;
    setCaBusy(true);
    setCAError("");
    try {
      const result = await captureCA(workspace, selected.deviceId);
      await refreshDevices();
      if (result.installed) toast("抓包证书已安装", "ok");
      else if (selected.platform === "android" || selected.platform === "harmony")
        toast("证书已放到设备上，请在系统设置中信任", "info");
      else toast("证书文件已生成，请在 iPhone 上手动安装并信任", "info");
    } catch (reason) {
      setCAError(reason instanceof Error ? reason.message : "证书安装失败。");
    } finally {
      setCaBusy(false);
    }
  }

  async function saveRename() {
    if (!online || renaming || renameReason) return;
    setRenaming(true);
    setRenameError("");
    try {
      await renameDevice(workspace, renameId, renameValue.trim());
      await refreshDevices();
      setRenameId("");
      toast("设备名称已更新", "ok");
    } catch (reason) {
      setRenameError(reason instanceof Error ? reason.message : "改名失败。");
    } finally {
      setRenaming(false);
    }
  }

  async function act(params: Record<string, unknown>) {
    if (!view.active || !selected || !canAct) return false;
    setFrameBusy(true);
    setFrameError("");
    try {
      const result = await actOnDevice(workspace, selected.deviceId, params);
      if (!view.active) return false;
      const outcome = result && typeof result === "object" ? result as { ok?: boolean } : undefined;
      if (outcome?.ok === false) throw new Error("设备没有执行这次操作。");
      setInspection(undefined);
      setSelectedNodeId("");
      setInspectionError("");
      return true;
    } catch (reason) {
      if (view.active) setFrameError(deviceErrorMessage(reason, selected, "设备操作失败。"));
      return false;
    } finally {
      if (view.active) setFrameBusy(false);
    }
  }

  function tapSelectedNode() {
    if (!selectedNode) return;
    const x = Math.round((selectedNode.bounds[0] + selectedNode.bounds[2]) / 2);
    const y = Math.round((selectedNode.bounds[1] + selectedNode.bounds[3]) / 2);
    void act({ action: "tap", x, y });
  }

  function toggleInspector() {
    if (inspecting) {
      setInspectMode(false);
      return;
    }
    if (preparingTarget) return;
    setInspectionError("");
    setInspectMode(true);
    setPanel("inspect");
    if (compactLayout) setDrawer("inspection");
  }

  async function captureCurrentFrame(): Promise<Blob> {
    if (inspecting && inspection?.image) {
      return await imageSrcToPngBlob(inspection.image);
    }
    const blob = await previewCaptureRef.current?.();
    if (!blob) throw new Error("当前没有可截取的画面。");
    return blob;
  }

  async function saveScreenshot() {
    if (!selected || captureReason) return;
    setCaptureBusy(true);
    try {
      const blob = await captureCurrentFrame();
      downloadBlob(blob, screenshotFilename(deviceLabel(selected)));
      toast("截图已保存", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "截图保存失败。", "err");
    } finally {
      setCaptureBusy(false);
    }
  }

  async function copyScreenshot() {
    if (!selected || captureReason) return;
    setCaptureBusy(true);
    try {
      const blob = await captureCurrentFrame();
      await copyImageBlobToClipboard(blob);
      toast("已复制截图到剪贴板", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复制截图失败。", "err");
    } finally {
      setCaptureBusy(false);
    }
  }

  async function submitText(event: FormEvent) {
    event.preventDefault();
    if (!text.trim()) return;
    if (await act({ action: "type", text })) setText("");
  }

  const addDrawer = (
    <Drawer
      open={addOpen}
      onClose={() => setAddOpen(false)}
      title="添加设备"
      closeDisabledReason={connecting ? "正在提交无线连接" : undefined}
      width={560}
      footer={addTab === "usb"
        ? <Button
            size="sm"
            variant="ghost"
            icon={<Wifi size={16} strokeWidth={1.75} />}
            onClick={() => setAddTab("wireless")}
          >
            无线连接
          </Button>
        : undefined}
    >
      <div inert={connecting}>
        <Tabs
          items={[{ id: "usb", label: "USB" }, { id: "wireless", label: "无线" }]}
          value={addTab}
          onChange={id => setAddTab(id as AddTab)}
        />
      </div>
      {addTab === "usb" ? (
        <div className="devices-add-usb">
          <p className="devices-add-intro">用数据线连接手机或启动模拟器,设备会自动出现。</p>
          <div className="devices-usb-list" aria-label="各平台需要打开的开关">
            {[
              ["Android", "USB 调试 + 信任此电脑"],
              ["iOS", "开发者模式 + 信任此电脑"],
              ["HarmonyOS", "HDC 调试 + 授权此电脑"],
            ].map(([name, detail]) => (
              <div className="devices-usb-row" key={name}>
                <strong>{name}</strong>
                <span>{detail}</span>
              </div>
            ))}
          </div>
          <p className="devices-note">连接后会自动发现,不需要填写地址。</p>
          {visibleDevices.length > 0 && (
            <div className="devices-discovered">
              <span>已发现 {visibleDevices.length} 台设备</span>
              <span>{visibleDevices.map(device => deviceLabel(device)).join(" · ")}</span>
            </div>
          )}
        </div>
      ) : (
        <WirelessConnection
          key={workspace}
          busy={connecting}
          setBusy={setConnecting}
          onConnected={result => {
            setAddOpen(false);
            setPlatform("");
            if (result.deviceId) setSelectedId(result.deviceId);
          }}
        />
      )}
    </Drawer>
  );

  const groupsDrawer = (
    <Drawer
      open={groupsOpen}
      onClose={() => setGroupsOpen(false)}
      title="设备组合"
      width={560}
    >
      <DeviceGroups devices={visibleDevices} showHeading={false} />
    </Drawer>
  );

  function deviceTool(tab: "apps" | "logs") {
    if (!selected) return null;
    if (tab === "logs") {
      return <LogPanel key={selected.deviceId} workspace={workspace} deviceId={selected.deviceId} active />;
    }
    return (
      <AppManagement
        key={`${workspace}:${selected.deviceId}`}
        workspaceId={workspace}
        workspaceInfo={workspaceInfo}
        device={selected}
        online={online}
      />
    );
  }

  function selectDetailTab(id: string) {
    if (id !== "logs" && id !== "apps") {
      setDrawer("overview");
      return;
    }
    setPanel(id);
    // The desktop dock already owns the tool, including any open log stream.
    setDrawer(compactLayout ? id : undefined);
    if (!compactLayout) {
      requestAnimationFrame(() => dock.current?.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]')?.focus());
    }
  }

  const overview = selected && (
    <div className="devices-detail">
      <section className="devices-section">
        <h3>基本信息</h3>
        <dl className="devices-kv">
          <div><dt>平台</dt><dd>{platformLabel(selected.platform)} · {deviceKindLabel(selected.kind)}</dd></div>
          <div><dt>系统</dt><dd>{selected.osVersion || "—"}</dd></div>
          <div><dt>连接</dt><dd>{connectionLabel(selected.connection)}</dd></div>
          <div><dt>占用</dt><dd>{deviceOccupiedText(selected)}</dd></div>
          <div>
            <dt>执行器</dt>
            <dd>{selected.ready ? "已准备" : "未准备"}</dd>
          </div>
          <div><dt>设备 ID</dt><dd><code>{selected.deviceId}</code></dd></div>
        </dl>
      </section>
      <section className="devices-section">
        <div className="devices-section-head">
          <h3>执行器</h3>
          {state && <StatusDot tone={state.tone} label={state.label} title={state.detail} />}
        </div>
        <p className="devices-note">
          {selected.launcherExited
            ? "XCTest 启动进程已退出，请重新准备设备。"
            : selected.ready
              ? "执行器已准备，可以运行授权应用的用例。"
              : "这台设备还没有准备执行器。"}
        </p>
      </section>
      <section className="devices-section">
        <h3>代理与证书</h3>
        {(selected.proxy?.address || selected.proxy?.hint) && (
          <p className="devices-note">
            {selected.proxy?.address && <>计划代理地址 <code>{selected.proxy.address}</code></>}
            {selected.platform === "ios" && selected.kind === "physical" && selected.proxy?.address ? (
              <><br />开始抓包时会自动配置 Wi-Fi 代理，再由手机发出探测请求，确认能否到达 Mac。</>
            ) : selected.proxy?.hint && <><br />代理提示 {selected.proxy.hint}</>}
          </p>
        )}
        <div className="devices-inline">
          <ShieldCheck size={16} strokeWidth={1.75} />
          <span className="devices-note">
            抓包证书
            <StatusDot
              tone={selected.ca?.status === "ready" ? "ok" : selected.ca?.status === "needs_setup" ? "warn" : "muted"}
              label={captureCALabel(selected.ca)}
            />
          </span>
          {selected.ca?.status !== "ready" && (
            <Button size="sm" variant="primary" disabled={!online || caBusy} onClick={() => void installCA()}>
              {caBusy ? "安装中..." : "安装证书"}
            </Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              const deviceId = selected.deviceId;
              setDrawer(undefined);
              navigate("network", { deviceId });
            }}
          >
            打开抓包
          </Button>
        </div>
        {selected.ca?.status === "unknown" && (
          <p className="devices-note">{selected.ca.basis || "这个平台没有只读的证书查询接口。"}</p>
        )}
        {caError && <p className="devices-note">{caError}</p>}
      </section>
    </div>
  );

  const sidePanelContent = (
    <>
      <Tabs items={panelItems} value={panel} onChange={id => setPanel(id as Panel)} />
      <div className="device-side-content">
        {panel === "inspect" && (
          <div className="device-inspect-panel">
            <div className="device-panel-actions">
              <Button
                size="sm"
                variant="secondary"
                icon={<RefreshCw size={15} strokeWidth={1.75} />}
                disabled={!selected || !online || inspectionBusy || !!preparingId || frameBusy}
                onClick={() => void inspectTree()}
              >
                {inspectionBusy ? "读取中..." : "刷新界面"}
              </Button>
              {inspecting && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!selectedNode || !canAct}
                  onClick={tapSelectedNode}
                >
                  点击所选
                </Button>
              )}
            </div>
            {inspectionError && <Banner tone="err">{inspectionError}</Banner>}
            {inspection?.source === "run-evidence" && (
              <Banner tone="info">
                执行中证据快照 · 捕获于 {formatCaptureTime(inspection.capturedAt)}
                {inspection.casePath || inspection.caseId ? ` · 用例 ${inspection.casePath || inspection.caseId}` : ""}
                {inspection.runId ? ` · 运行 ${inspection.runId.slice(0, 8)}` : ""}
                。这不是实时读取，执行结束后请刷新界面。
              </Banner>
            )}
            {!inspection ? (
              <EmptyState
                icon={<ScanSearch size={32} strokeWidth={1.75} />}
                title={inspectionBusy
                  ? "正在读取界面"
                  : inspectionErrorCode === "DEVICE_OBSERVATION_EXECUTING"
                    ? "设备正在执行"
                    : "还没有界面树"}
                description={inspectionBusy
                  ? "稍后显示元素和定位建议。"
                  : inspectionError || "点击刷新界面读取当前元素。"}
              />
            ) : launcherMatch(inspection.appId, selected?.platform ?? "") ? (
              <EmptyState
                icon={<ScanSearch size={32} strokeWidth={1.75} />}
                title="当前在系统桌面"
                description={`前台是桌面（${inspection.appId}），未检测到前台 App。先在设备上启动要检查的 App，再刷新界面。`}
              />
            ) : (
              <>
                <div className="device-tree-search">
                  <ScanSearch size={14} strokeWidth={1.75} aria-hidden="true" />
                  <input
                    value={treeQuery}
                    onChange={event => setTreeQuery(event.target.value)}
                    placeholder="筛选元素"
                    aria-label="筛选元素"
                  />
                  <span>{filteredNodes.length}</span>
                </div>
                <div className="device-tree-scroll">
                  {inspection.tree.length === 0 ? (
                    <p className="devices-note">
                      {inspection.source === "run-evidence"
                        ? "这张证据快照没有界面树，只能查看截图；执行产生带界面树的证据后再刷新。"
                        : "这次观察没有返回界面树。"}
                    </p>
                  ) : searching ? (
                    filteredNodes.length ? (
                      <ul className="tree-list tree-list-flat">
                        {filteredNodes.map(node => (
                          <li key={node.nodeId}>
                            <button
                              type="button"
                              className={"tree-node tree-node-flat" + (selectedNodeId === node.nodeId ? " selected" : "")}
                              onClick={() => selectNode(node.nodeId)}
                            >
                              <span className="tree-node-label">
                                {node.text || node.id || node.label || node.class || node.nodeId}
                              </span>
                            </button>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="devices-note">没有匹配的控件。</p>
                    )
                  ) : (
                    <InspectorElementTree
                      nodes={inspection.tree}
                      selectedId={selectedNodeId}
                      onSelect={selectNode}
                      expanded={expandedIds}
                      toggle={toggleTreeNode}
                    />
                  )}
                </div>
                <InspectorProperties snapshot={inspection} selected={selectedNode} />
              </>
            )}
          </div>
        )}
        {panel !== "inspect" && deviceTool(panel)}
      </div>
    </>
  );

  const returnAction = onReturnToRun && (
    <Button size="sm" onClick={onReturnToRun}>返回运行计划</Button>
  );
  return (
    <div className="devices-page" data-testid="devices-page">
      {!online ? (
        <>
          <PageHeader title="设备" actions={returnAction} />
          <div className="devices-unavailable">
            <EmptyState
              icon={<Smartphone size={32} strokeWidth={1.75} />}
              title="引擎未连接"
              description="连接后会自动读取本机、USB 和网络上的设备。"
              action={
                <Button size="sm" disabled={connection === "connecting"} onClick={reconnect}>
                  {connection === "connecting" ? "连接中…" : "重新连接"}
                </Button>
              }
            />
          </div>
        </>
      ) : !visibleDevices.length ? (
        <>
          <PageHeader title="设备" actions={returnAction} />
          <EmptyState
            icon={<Smartphone size={32} strokeWidth={1.75} />}
            title="还没有设备"
            description="用 USB 连上手机或启动模拟器,会自动出现在这里。"
            action={
              <div className="devices-empty-actions">
                <Button onClick={() => { setAddTab("wireless"); setAddOpen(true); }}>无线连接</Button>
                <Button variant="secondary" icon={<FolderOpen size={15} strokeWidth={1.75} />} onClick={() => setGroupsOpen(true)}>
                  设备组合
                </Button>
              </div>
            }
          />
        </>
      ) : (
        <div className="device-studio">
          <header className="device-studio-head">
            <span className="device-studio-title">
              设备
              <span className="device-studio-count">{visibleDevices.length}</span>
            </span>
            <div className="device-studio-actions">
              {returnAction}
              <Select aria-label="平台筛选" value={platform} onChange={event => setPlatform(event.target.value as Platform | "")}>
                <option value="">全部平台</option>
                <option value="android">Android</option>
                <option value="ios">iOS</option>
                <option value="harmony">HarmonyOS</option>
              </Select>
              <Button
                variant="secondary"
                size="sm"
                icon={<FolderOpen size={15} strokeWidth={1.75} />}
                onClick={() => setGroupsOpen(true)}
              >
                设备组合
              </Button>
              <Button
                variant="primary"
                size="sm"
                icon={<Plus size={15} strokeWidth={1.75} />}
                onClick={() => { setAddTab("usb"); setAddOpen(true); }}
              >
                添加设备
              </Button>
            </div>
          </header>
          {discoveryNotices.length > 0 && (
            <div className="device-studio-notices">
              {discoveryNotices.map(notice => (
                <Banner key={notice.platform} tone="warn">
                  {platformLabel(notice.platform)} 设备读取失败：{notice.reason || notice.message}
                  {notice.reason && notice.reason !== notice.message ? `（${notice.message}）` : ""}
                </Banner>
              ))}
            </div>
          )}
          <div className="device-studio-columns">
          <aside
            className={"device-list" + (leftPanel.collapsed ? " is-icon-collapsed" : "")}
            aria-label="设备列表"
            style={{ width: leftPanel.width, flex: "0 0 auto" }}
          >
            <div className="device-list-head">
              <span>在线设备</span>
              <Badge tone="muted">{listedDevices.length}</Badge>
            </div>
            <div className="device-list-rows">
              {listedDevices.map(device => {
                const itemState = deviceStatus(device);
                return (
                  <button
                    type="button"
                    key={device.deviceId}
                    className={[
                      "ui-list-row",
                      "device-list-row",
                      device.deviceId === selectedId ? "is-selected" : "",
                    ].filter(Boolean).join(" ")}
                    onClick={() => setSelectedId(device.deviceId)}
                  >
                    <span className="device-list-platform"><PlatformIcon device={device} /></span>
                    <span className="device-list-copy">
                      <strong title={deviceLabel(device)}>{deviceLabel(device)}</strong>
                      <span title={`${platformLabel(device.platform)} · ${deviceKindLabel(device.kind)} · ${connectionLabel(device.connection)}`}>
                        {platformLabel(device.platform)} · {deviceKindLabel(device.kind)} · {connectionLabel(device.connection)}
                      </span>
                    </span>
                    <StatusDot tone={itemState.tone} label={itemState.label} title={itemState.detail} />
                  </button>
                );
              })}
              {degradedRows.filter(({ failure }) => !platform || platform === failure.platform).map(({ failure, transportState }) => {
                const label = transportState === "unauthorized" ? "未授权" : "离线";
                const copy = transportState === "unauthorized"
                  ? "USB 调试未授权,在设备上允许此电脑"
                  : "连接已离线,重新连接后自动恢复";
                const Icon = platformIcons[failure.platform];
                return (
                  <div
                    key={failure.debugTarget}
                    className="ui-list-row device-list-row is-degraded"
                    aria-disabled="true"
                    title={failure.message}
                  >
                    <span className="device-list-platform"><Icon size={17} strokeWidth={1.75} aria-hidden="true" /></span>
                    <span className="device-list-copy">
                      <strong title={failure.debugTarget}>{failure.debugTarget}</strong>
                      <span title={copy}>{copy}</span>
                    </span>
                    <StatusDot tone="muted" label={label} title={failure.message} />
                  </div>
                );
              })}
            </div>
            <button
              type="button"
              className="device-list-add"
              onClick={() => { setAddTab("wireless"); setAddOpen(true); }}
            >
              <Wifi size={16} strokeWidth={1.75} />
              <span>无线连接</span>
            </button>
          </aside>
          <ResizeHandle handleProps={leftPanel.handleProps} dragging={leftPanel.dragging} />

          <section className="device-stage-panel" aria-label="设备实时画面">
            <header className="device-stage-toolbar">
              <div className="device-stage-identity">
                {selected && <PlatformIcon device={selected} />}
                <div>
                  <strong title={selected ? deviceLabel(selected) : undefined}>{selected ? deviceLabel(selected) : "选择设备"}</strong>
                  <span id={captureHintId}>{captureReason || (selected && `${platformLabel(selected.platform)} · ${deviceKindLabel(selected.kind)} · ${selected.osVersion || "系统待确认"}`)}</span>
                </div>
                {state && <StatusDot tone={state.tone} label={state.label} title={state.detail} />}
              </div>
              <div className="device-stage-actions">
                <Button
                  size="sm"
                  variant={needsPrepare ? "primary" : "secondary"}
                  icon={<Cable size={15} strokeWidth={1.75} />}
                  disabled={!selected || !online || !!preparingId || inspectionBusy || frameBusy}
                  disabledReason={!selected
                    ? "先选择设备"
                    : !online
                      ? "等待 Engine 连接"
                      : preparingId
                        ? "正在准备设备"
                        : undefined}
                  onClick={() => void performPrepare()}
                >
                  {preparingId ? "准备中..." : "准备设备"}
                </Button>
                <Button
                  size="sm"
                  variant={activeRecording ? "primary" : "ghost"}
                  icon={activeRecording
                    ? <Square size={15} strokeWidth={1.75} />
                    : <CirclePlay size={15} strokeWidth={1.75} />}
                  disabledReason={recordingReason()}
                  onClick={() => void beginRecording()}
                >
                  {activeRecording
                    ? activeRecording.stopping
                      ? "正在停止"
                      : activeRecording.state === "preparing"
                        ? "停止回放"
                        : "结束录制"
                    : recordingAction === "start" ? "正在开始" : "开始录制"}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Camera size={15} strokeWidth={1.75} />}
                  disabled={!!captureReason}
                  aria-describedby={captureReason ? captureHintId : undefined}
                  title={captureReason ?? "保存当前画面为 PNG 截图"}
                  onClick={() => void saveScreenshot()}
                >
                  截图
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Copy size={15} strokeWidth={1.75} />}
                  disabled={!!captureReason}
                  aria-describedby={captureReason ? captureHintId : undefined}
                  title={captureReason ?? "复制当前画面到剪贴板"}
                  onClick={() => void copyScreenshot()}
                >
                  复制
                </Button>
                <Button
                  size="sm"
                  variant={inspecting ? "secondary" : "ghost"}
                  icon={<ScanSearch size={15} strokeWidth={1.75} />}
                  aria-pressed={inspecting}
                  disabledReason={!inspecting && preparingTarget ? "设备正在准备" : undefined}
                  title={inspecting ? "退出检查模式，恢复直接操控（Esc）" : "进入检查模式，点击屏幕选中控件"}
                  onClick={toggleInspector}
                >
                  {inspecting ? "退出检查" : "元素检查"}
                </Button>
                <Menu
                  ariaLabel="更多设备操作"
                  trigger={<Ellipsis size={16} strokeWidth={1.75} />}
                  items={[
                    {
                      label: "无线连接",
                      onSelect: () => { setAddTab("wireless"); setAddOpen(true); },
                      disabledReason: online ? undefined : "等待 Engine 连接",
                    },
                    {
                      label: "设备详情",
                      onSelect: () => setDrawer("overview"),
                      disabledReason: selected ? undefined : "先选择设备",
                    },
                    ...(selected?.platform === "harmony" && selected.kind === "physical" ? [{
                      label: "导入执行器签名",
                      onSelect: () => setHarmonySigning({ mode: "executor" }),
                      disabledReason: !online ? "等待 Engine 连接" : preparingId ? "设备正在准备" : undefined,
                    }] : []),
                    ...harmonyApplications.map(app => ({
                      label: `导入 ${app.name} 的签名（${app.packageId}）`,
                      keywords: `${app.name} ${app.packageId}`,
                      onSelect: () => setHarmonySigning({
                        mode: "app",
                        bundleId: app.packageId,
                        applicationKey: app.key,
                      }),
                      disabledReason: !online ? "等待 Engine 连接" : preparingId ? "设备正在准备" : undefined,
                    })),
                    {
                      label: "改名...",
                      onSelect: () => {
                        if (!selected) return;
                        setRenameValue(deviceLabel(selected));
                        setRenameError("");
                        setRenameId(selected.deviceId);
                      },
                      disabledReason: selected ? undefined : "先选择设备",
                    },
                    {
                      label: "刷新画面",
                      onSelect: () => setFrameRevision(value => value + 1),
                      disabledReason: selected ? undefined : "先选择设备",
                    },
                  ]}
                />
              </div>
            </header>

            <div className="device-stage-notices">
              {prepareError && prepareError.deviceId === selectedId ? (
                <PrepareFailure
                  diagnostic={prepareError.diagnostic}
                  message={prepareError.message}
                  preparing={Boolean(preparingId)}
                  online={online}
                  onRetry={() => void performPrepare()}
                  onRefresh={() => void refreshDevices()}
                  onWireless={() => {
                    setAddTab("wireless");
                    setAddOpen(true);
                  }}
                  onSigning={selected?.platform === "harmony" && selected.kind === "physical"
                    ? () => setHarmonySigning({ mode: "executor" })
                    : undefined}
                />
              ) : selected?.launcherExited && !preparingId && !selected.occupiedBy ? (
                <Banner tone="warn" className="device-prepare-error">
                  XCTest 启动进程已退出，原会话已失效。点击「准备设备」重新启动执行器。
                </Banner>
              ) : null}
              {frameError && <Banner tone="err">{frameError}</Banner>}
            </div>

            <div className="device-stage-body" ref={stage}>
              {selected ? (
                <>
                  <div
                    className={"device-live-frame" + (inspecting ? " is-inspecting" : "")}
                    style={{ aspectRatio: screenSize ? `${screenSize.width} / ${screenSize.height}` : "9 / 19.5" }}
                  >
                    {inspecting && (
                      <span className="device-inspect-badge" role="status">
                        <ScanSearch size={12} strokeWidth={2} aria-hidden="true" />
                        {inspection?.source === "run-evidence"
                          ? "执行中证据快照 · 点击只选中控件 · Esc 退出"
                          : "检查中 · 点击不会操控设备 · Esc 退出"}
                      </span>
                    )}
                    {inspecting && inspection ? (
                      /*
                       * 检查模式用 observe 的静态截图做底图,高亮框与截图同帧,
                       * 不会出现实时视频前进后框对不上的错位。点击命中该点最深层控件。
                       */
                      <div className="device-inspect-stage">
                        {inspection.image ? (
                          <>
                            <img
                              className="preview-media device-inspect-image"
                              src={inspection.image}
                              alt="设备截图"
                              draggable={false}
                            />
                            <InspectorOverlay snapshot={inspection} selected={selectedNodeId} />
                            <div
                              className="device-touch-surface device-inspect-hitlayer"
                              aria-label="点击选择控件"
                              onPointerDown={event => {
                                if (event.button !== 0) return;
                                inspectAt(event.clientX, event.clientY);
                              }}
                            />
                          </>
                        ) : (
                          <div className="device-live-empty">
                            <ScanSearch size={28} strokeWidth={1.75} />
                            <span>
                              {inspection.source === "run-evidence"
                                ? "这条执行中证据只有界面树，没有截图；请在右侧面板查看元素。"
                                : "这次观察没有返回截图；请在右侧面板查看元素。"}
                            </span>
                          </div>
                        )}
                      </div>
                    ) : (
                      <Preview
                        key={`${workspace}:${selected.deviceId}:${frameRevision}`}
                        workspace={workspace}
                        deviceId={selected.deviceId}
                        onGeometry={setPreview}
                        onAction={canAct && !inspecting ? act : undefined}
                        captureRef={previewCaptureRef}
                      />
                    )}
                    {frameBusy && <span className="device-frame-busy">正在操作...</span>}
                  </div>
                  <p className="device-frame-caption">
                    {selected.name || platformLabel(selected.platform)}
                    {screenSize && ` · ${screenSize.width} × ${screenSize.height}`}
                    {inspecting ? " · 检查模式" : ""}
                    {inspecting && inspection?.source === "run-evidence"
                      ? ` · 证据快照 ${formatCaptureTime(inspection.capturedAt)}`
                      : ""}
                  </p>
                </>
              ) : (
                <EmptyState
                  icon={<Smartphone size={32} strokeWidth={1.75} />}
                  title={platform && !listedDevices.length ? "当前平台没有在线设备" : "选择一台设备"}
                  description={platform && !listedDevices.length ? "切换平台或添加设备。" : "从左侧设备列表选择要操作的设备。"}
                />
              )}
            </div>

            <footer className="device-controls">
              <form className="device-text-entry" onSubmit={event => void submitText(event)}>
                <Keyboard size={15} strokeWidth={1.75} aria-hidden="true" />
                <input
                  value={text}
                  onChange={event => setText(event.target.value)}
                  placeholder="输入文字后发送到当前设备"
                  aria-label="要输入的文字"
                  disabled={!canAct}
                />
                <Button size="sm" type="submit" disabled={!canAct || !text.trim()}>
                  发送
                </Button>
              </form>
              <div className="device-key-row" aria-label="设备按键">
                <Button size="sm" variant="ghost" disabled={!canAct} onClick={() => void act({ action: "back" })}>
                  <ArrowLeft size={14} strokeWidth={1.75} /> 返回
                </Button>
                <Button size="sm" variant="ghost" disabled={!canAct} onClick={() => void act({ action: "home" })}>
                  <House size={14} strokeWidth={1.75} /> 主页
                </Button>
                <Button size="sm" variant="ghost" disabled={!canAct} onClick={() => void act({ action: "key", key: "Enter" })}>
                  <CornerDownLeft size={14} strokeWidth={1.75} /> 回车
                </Button>
              </div>
            </footer>
          </section>

          {!compactLayout && (
            <>
            <ResizeHandle handleProps={rightPanel.handleProps} dragging={rightPanel.dragging} />
            <aside ref={dock} className="device-side-panel" style={{ width: rightPanel.width, flex: "0 0 auto" }}>
              {sidePanelContent}
            </aside>
            </>
          )}
          </div>
        </div>
      )}

      {groupsDrawer}
      {addDrawer}
      <Dialog
        open={recordingTargetOpen}
        onClose={() => {
          if (!recordingBusy) setRecordingTargetOpen(false);
        }}
        title="选择录制应用"
        footer={
          <Button size="sm" disabled={recordingBusy} onClick={() => setRecordingTargetOpen(false)}>
            取消
          </Button>
        }
      >
        <p className="devices-note">选择这次录制归属的应用。</p>
        <ul className="device-app-list">
          {deviceApplications.map(app => (
            <li key={app.key}>
              <button
                type="button"
                disabled={recordingBusy}
                onClick={() => void startRecordingFor(app)}
              >
                <span>{app.name}</span>
                <small>{app.packageId}</small>
              </button>
            </li>
          ))}
        </ul>
      </Dialog>
      {harmonySigning && selected?.platform === "harmony" && selected.kind === "physical"
        && (harmonySigning.mode !== "app" || activeHarmonySigningApp) && (
        <HarmonySigning
          key={`${workspace}:${selected.deviceId}:${harmonySigning.mode}:${harmonySigning.mode === "app" ? `${harmonySigning.applicationKey}:${harmonySigning.bundleId}` : ""}`}
          deviceId={selected.deviceId}
          bundleId={harmonySigning.mode === "app" ? harmonySigning.bundleId : undefined}
          onClose={() => setHarmonySigning(undefined)}
          onImported={() => {
            const mode = harmonySigning.mode;
            setHarmonySigning(undefined);
            if (mode === "app") {
              toast("应用签名已导入", "ok");
              return;
            }
            toast("执行器签名已导入", "ok");
            void performPrepare();
          }} />
      )}
      {selected && drawer && (compactLayout || drawer === "overview") && (
        <Drawer
          open
          onClose={() => setDrawer(undefined)}
          title={drawer === "inspection" ? "设备检查" : deviceLabel(selected)}
          width={drawer === "inspection" ? 420 : 560}
        >
          <div className="device-side-panel-content">
            {drawer === "inspection" ? sidePanelContent : (
              <>
                <Tabs items={detailItems} value={drawer} onChange={selectDetailTab} />
                <div className="device-side-content">
                  {drawer === "overview" ? overview : deviceTool(drawer)}
                </div>
              </>
            )}
          </div>
        </Drawer>
      )}
      <Dialog
        open={Boolean(renameId)}
        onClose={() => setRenameId("")}
        closeDisabledReason={renaming ? "正在保存名称" : undefined}
        title="设备名称"
        footer={
          <>
            <Button size="sm" disabled={renaming} onClick={() => setRenameId("")}>取消</Button>
            <Button size="sm" variant="primary" disabled={renaming} disabledReason={renameReason} onClick={() => void saveRename()}>保存</Button>
          </>
        }
      >
        <Field label="名称" error={renameReason || renameError}>
          <input
            className="devices-control"
            value={renameValue}
            disabled={renaming}
            onChange={event => {
              setRenameError("");
              setRenameValue(event.target.value);
            }}
            autoFocus
          />
        </Field>
      </Dialog>
    </div>
  );
}

export const Devices = DevicesPage;
export default DevicesPage;
