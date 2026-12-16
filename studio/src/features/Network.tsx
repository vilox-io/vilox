import { useEffect, useRef, useState } from "react";
import {
  ChevronDown,
  CircleCheck,
  Copy,
  Eraser,
  FileJson,
  MessageCircleQuestion,
  RadioTower,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import type { MockRule } from "../generated/protocol";
import type { DeviceView } from "../studio-state";
import { deviceName } from "../device-display";
import { deviceErrorMessage } from "../device-state";
import { useStudio } from "../StudioContext";
import { Button, Dialog, EmptyState, Menu, PageHeader, Skeleton, StatusDot, Tabs, toast } from "../ui";
import { ResizeHandle, usePanelResize } from "../resizable";
import { durationText, flowLocation, flowMockLabel, isMockableFlow, methodClass } from "../network-inspection";
import { fileName } from "../report-download";
import { DeviceScopePicker } from "./capture/DeviceScopePicker";
import { askViloxPayload, flowRestoreFromHash } from "./capture/askVilox";
import { EnvironmentTag } from "./mock/EnvironmentTag";
import { FlowInspector } from "./mock/FlowInspector";
import { MockRuleEditor } from "./mock/MockRuleEditor";
import { MockRuleList, MockSceneBar, type RuleAction } from "./mock/MockRuleList";
import { activeScene, ruleForFlow, selectedResponseId } from "./mock/model";
import { PluginActions } from "./plugins/PluginActions";
import {
  captureCA,
  captureClear,
  captureFlows,
  captureStart,
  captureStop,
  mockDelete,
  mockFromFlow,
  mockList,
  mockSave,
  mockScene,
  mockSelect,
  type CaptureCA,
  type CaptureFlowSummary,
  type MockList,
} from "./mock/rpc";
import "../styles/network.css";

type MainTab = "traffic" | "rules";

let pendingCapture = Promise.resolve();

type DialogState =
  | { kind: "scene-new"; value: string }
  | { kind: "scene-delete"; value: string }
  | { kind: "rule-rename"; value: string; rule: MockRule }
  | { kind: "rule-delete"; rule: MockRule };

function statusClass(status?: number) {
  if (status === undefined) return "";
  if (status >= 500) return "is-error";
  if (status >= 400) return "is-warn";
  if (status >= 200 && status < 300) return "is-ok";
  return "";
}

function copyText(value: string, message = "已复制") {
  void navigator.clipboard.writeText(value).then(
    () => toast(message, "ok"),
    () => toast("复制失败", "err"),
  );
}

function flowOrder(left: CaptureFlowSummary, right: CaptureFlowSummary) {
  const openOrder = Number(right.lifecycle === "open") - Number(left.lifecycle === "open");
  return openOrder || right.at.localeCompare(left.at) || (right.seq ?? 0) - (left.seq ?? 0);
}

function clearError(reason: unknown) {
  const message = reason instanceof Error ? reason.message : "清空流量失败";
  if (message.startsWith("CAPTURE_OWNER_CONFLICT:")) {
    return "运行正在使用抓包数据，结束后才能清空。" + message.slice("CAPTURE_OWNER_CONFLICT:".length).trim();
  }
  return message;
}

export default function CapturePage({
  workspace,
  devices,
  deviceId,
  restoreFlowId,
  restoreArchive,
  online,
  reconnect,
  openRun,
  navigate,
  subscribeEngineEvents,
}: {
  workspace: string;
  devices: DeviceView[];
  deviceId?: string;
  restoreFlowId?: string;
  restoreArchive?: boolean;
  online: boolean;
  reconnect: () => void;
  openRun: (runId: string) => void;
  navigate: ReturnType<typeof useStudio>["navigate"];
  subscribeEngineEvents: ReturnType<typeof useStudio>["subscribeEngineEvents"];
}) {
  const [mainTab, setMainTab] = useState<MainTab>("traffic");
  const [library, setLibrary] = useState<MockList | null>(null);
  const [libraryError, setLibraryError] = useState("");
  const [selectedRuleId, setSelectedRuleId] = useState("");
  const [selectedFlowId, setSelectedFlowId] = useState("");
  const [deviceFilter, setDeviceFilter] = useState(deviceId ?? "");
  const [flowQuery, setFlowQuery] = useState("");
  const [activeQuery, setActiveQuery] = useState("");
  const [flows, setFlows] = useState<CaptureFlowSummary[]>([]);
  const [flowsLoading, setFlowsLoading] = useState(false);
  const [flowsError, setFlowsError] = useState("");
  const [flowRevision, setFlowRevision] = useState(0);
  const [mockingFlow, setMockingFlow] = useState("");
  const [ruleQuery, setRuleQuery] = useState("");
  const [onlyEnabled, setOnlyEnabled] = useState(false);
  const [fileChanged, setFileChanged] = useState(false);
  const [editorEpoch, setEditorEpoch] = useState(0);
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [dialogBusy, setDialogBusy] = useState(false);
  const [captureSession, setCaptureSession] = useState<Record<string, string>>({});
  const [captureErrors, setCaptureErrors] = useState<Record<string, string>>({});
  const [captureLease, setCaptureLease] = useState("");
  const [captureBusy, setCaptureBusy] = useState("");
  const [ca, setCA] = useState<CaptureCA | null>(null);
  const [caBusy, setCABusy] = useState(false);
  const [caError, setCAError] = useState("");
  const [clearingFlows, setClearingFlows] = useState(false);
  const [includeArchive, setIncludeArchive] = useState(Boolean(restoreArchive));
  const flowEpoch = useRef(0);
  const restoredFlow = useRef("");
  const detailPanel = usePanelResize({
    storageKey: "vilox:panel:network:right",
    defaultWidth: 440,
    min: 340,
    max: 640,
    side: "right",
  });

  const rows = devices.map((device) => ({
    key: device.deviceId,
    name: device.name || device.deviceId,
    online: device.connection !== "offline",
    iosSimulator: device.platform === "ios" && device.kind === "simulator",
  }));
  const filter = rows.some(row => row.key === deviceFilter) ? deviceFilter : "";
  const scene = library ? activeScene(library) : null;
  const selectedRule = library?.rules.find((rule) => rule.ruleId === selectedRuleId) ?? null;
  const visibleFlows = flows.filter(flow => !filter || flow.deviceId === filter);
  const summary = visibleFlows.find(flow => flow.flowId === selectedFlowId) ?? null;
  const activeCount = rows.filter(row => row.online && captureSession[row.key]).length;
  const onlineRows = rows.filter(row => row.online);
  const devicesByID = new Map(devices.map(device => [device.deviceId, device]));
  const clearScope = filter ? rows.find(row => row.key === filter) : null;
  const clearDevice = filter ? devicesByID.get(filter) : undefined;
  const restoreTarget =
    clearScope &&
    clearScope.online &&
    !captureSession[filter] &&
    clearDevice &&
    (clearDevice.platform === "android" || clearDevice.kind === "physical")
      ? filter
      : "";
  const caFile = ca?.file ?? "";
  const detailOpen = Boolean(selectedRule || summary);

  function closeDetail() {
    setSelectedFlowId("");
    setSelectedRuleId("");
  }

  useEffect(() => {
    if (!summary || selectedRule || dialog) return;
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest(".mock-field-editor")) return;
      if (target?.closest(".code-editor-search")) return;
      closeDetail();
    }
    document.addEventListener("keydown", closeOnEscape);
    return () => document.removeEventListener("keydown", closeOnEscape);
  }, [summary, selectedRule, dialog]);

  useEffect(() => {
    if (!workspace || !online) return;
    const sessionID = crypto.randomUUID();
    const stream = new EventSource(
      "/__vilox/events?workspace=" + encodeURIComponent(workspace) + "&captureSession=" + encodeURIComponent(sessionID),
    );
    stream.onopen = () => setCaptureLease(sessionID);
    stream.onerror = () => {
      stream.close();
      setCaptureLease("");
      setCaptureSession({});
      toast("抓包连接已断开，请重新进入抓包页", "err");
    };
    return () => {
      stream.close();
      setCaptureLease("");
      setCaptureSession({});
      setCaptureErrors({});
    };
  }, [workspace, online]);

  function loadLibrary() {
    return mockList(workspace).then((value) => {
      setLibrary(value);
      setLibraryError("");
      return value;
    });
  }

  async function startDevices(deviceIDs: string[]) {
    if (!workspace || !online || !captureLease || !deviceIDs.length) return;
    const sessionID = captureLease;
    setCaptureBusy(deviceIDs.slice().sort().join("\n"));
    try {
      await (pendingCapture = pendingCapture.then(async () => {
        setCaptureErrors(current => {
          const next = { ...current };
          for (const id of deviceIDs) delete next[id];
          return next;
        });
        const results = await Promise.allSettled(deviceIDs.map(id => captureStart(workspace, id, sessionID)));
        const sessions: Record<string, string> = {};
        const errors: Record<string, string> = {};
        results.forEach((value, index) => {
          if (value.status === "fulfilled") {
            sessions[deviceIDs[index]] = value.value.proxy;
          } else {
            const id = deviceIDs[index];
            errors[id] = deviceErrorMessage(value.reason, devicesByID.get(id), "抓包启动失败");
          }
        });
        setCaptureSession(current => ({ ...current, ...sessions }));
        setCaptureErrors(current => {
          const next = { ...current, ...errors };
          for (const id of Object.keys(sessions)) delete next[id];
          return next;
        });
      }));
    } finally {
      setCaptureBusy("");
    }
  }

  async function clearFlows() {
    if (!workspace || !online || clearingFlows) return;
    const targetDevice = filter || undefined;
    setClearingFlows(true);
    try {
      await captureClear(workspace, targetDevice);
      flowEpoch.current += 1;
      setFlows(current => current.filter(flow => flow.runCell));
      setSelectedFlowId("");
      setFlowRevision(value => value + 1);
      toast(targetDevice ? "已清空本设备实时流量，运行归档保留" : "已清空全部实时流量，运行归档保留", "ok");
    } catch (reason) {
      toast(clearError(reason), "err");
    } finally {
      setClearingFlows(false);
    }
  }

  async function stopDevices(deviceIDs: string[], restore = false) {
    if (!workspace || !online || !captureLease || !deviceIDs.length) return;
    const sessionID = captureLease;
    setCaptureBusy(deviceIDs.slice().sort().join("\n"));
    const failures: string[] = [];
    const failureLabel = restore ? "恢复代理失败" : "停止抓包失败";
    try {
      await (pendingCapture = pendingCapture.then(async () => {
        await Promise.all(deviceIDs.map(async id => {
          try {
            await captureStop(workspace, id, sessionID);
            setCaptureErrors(current => {
              const next = { ...current };
              delete next[id];
              return next;
            });
            setCaptureSession(current => {
              const next = { ...current };
              delete next[id];
              return next;
            });
          } catch (reason) {
            const device = devicesByID.get(id);
            const message = deviceErrorMessage(reason, device, failureLabel);
            failures.push(`${device ? deviceName(device) : id.slice(-8)} · ${message}`);
            setCaptureErrors(current => ({ ...current, [id]: message }));
          }
        }));
      }));
    } finally {
      setCaptureBusy("");
    }
    if (failures.length) {
      toast(`${failureLabel} ${failures.join("；")}`, "err");
    } else {
      toast(restore ? "已检查当前网络的代理记录" : "已停止抓包", "ok");
    }
  }

  async function refreshLibrary() {
    try {
      return await loadLibrary();
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "Mock 规则读取失败", "err");
      return null;
    }
  }

  useEffect(() => {
    setDeviceFilter(deviceId ?? "");
  }, [deviceId]);

  useEffect(() => {
    setSelectedFlowId("");
    setSelectedRuleId("");
  }, [deviceFilter]);

  useEffect(() => {
    if (!workspace || !online) {
      setLibrary(null);
      return;
    }
    let active = true;
    setLibraryError("");
    void mockList(workspace)
      .then((value) => {
        if (active) setLibrary(value);
      })
      .catch((reason) => {
        if (active) setLibraryError(reason instanceof Error ? reason.message : "Mock 规则读取失败");
      });
    return () => {
      active = false;
    };
  }, [workspace, online]);

  useEffect(() => {
    const timer = window.setTimeout(() => setActiveQuery(flowQuery.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [flowQuery]);

  useEffect(() => {
    if (!workspace || !online) {
      setFlows([]);
      setFlowsError("");
      setFlowsLoading(false);
      return;
    }
    let cancelled = false;
    let querying = false;
    let changed = false;
    let timer = 0;
    function schedule() {
      changed = true;
      if (querying || timer) return;
      timer = window.setTimeout(() => {
        timer = 0;
        changed = false;
        void load();
      }, 100);
    }
    async function load() {
      querying = true;
      const requestEpoch = flowEpoch.current;
      try {
        const next = await captureFlows(workspace, activeQuery, includeArchive);
        if (cancelled || requestEpoch !== flowEpoch.current) return;
        setFlows(next.sort(flowOrder));
        setFlowsError("");
      } catch (reason) {
        if (!cancelled) setFlowsError(reason instanceof Error ? reason.message : "流量读取失败");
      } finally {
        querying = false;
        if (!cancelled) {
          setFlowsLoading(false);
          if (changed) schedule();
        }
      }
    }
    const unsubscribe = subscribeEngineEvents(event => {
      if (event.workspaceId === workspace && event.kind === "capture.flow") schedule();
    });
    setFlowsLoading(true);
    void load();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      unsubscribe();
    };
  }, [workspace, online, activeQuery, includeArchive, flowRevision, subscribeEngineEvents]);

  useEffect(() => {
    if (!restoreFlowId || restoredFlow.current === restoreFlowId || flowsLoading || !flows.length) return;
    if (!visibleFlows.some(flow => flow.flowId === restoreFlowId)) return;
    restoredFlow.current = restoreFlowId;
    setSelectedRuleId("");
    setSelectedFlowId(restoreFlowId);
  }, [restoreFlowId, flows, flowsLoading, visibleFlows]);

  async function loadCA() {
    if (!workspace || !online || caBusy) return;
    setCABusy(true);
    setCAError("");
    try {
      setCA(await captureCA(workspace));
    } catch (reason) {
      setCAError(reason instanceof Error ? reason.message : "证书读取失败");
    } finally {
      setCABusy(false);
    }
  }

  async function activateScene(name: string) {
    if (!library || name === scene?.name) return;
    try {
      await mockScene(workspace, "activate", name);
      await refreshLibrary();
      toast("已切换场景", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "切换场景失败", "err");
    }
  }

  async function pauseOrResumeAll() {
    if (!library || !scene) return;
    const enabled = Object.values(scene.selections).some((value) => typeof value === "string");
    try {
      if (enabled) {
        for (const rule of library.rules) {
          if (selectedResponseId(scene, rule.ruleId)) {
            await mockSelect(workspace, rule.ruleId, null);
          }
        }
      } else {
        for (const rule of library.rules) {
          if (!selectedResponseId(scene, rule.ruleId) && rule.responses[0]) {
            await mockSelect(workspace, rule.ruleId, rule.responses[0].responseId);
          }
        }
      }
      await refreshLibrary();
      toast(enabled ? "已暂停全部规则" : "已恢复全部规则", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "切换规则失败", "err");
    }
  }

  async function toggleRule(rule: MockRule, enabled: boolean) {
    if (!library) return;
    const responseId = enabled
      ? selectedResponseId(scene, rule.ruleId) ?? rule.responses[0]?.responseId ?? null
      : null;
    if (enabled && !responseId) {
      toast("这条规则还没有响应", "err");
      return;
    }
    try {
      await mockSelect(workspace, rule.ruleId, responseId);
      await refreshLibrary();
      toast(enabled ? `已开启 ${rule.name || rule.match.path}` : `已暂停 ${rule.name || rule.match.path}`, "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "切换规则失败", "err");
    }
  }

  async function selectResponse(rule: MockRule, responseId: string | null) {
    try {
      await mockSelect(workspace, rule.ruleId, responseId);
      await refreshLibrary();
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "选择响应失败", "err");
    }
  }

  async function starRule(rule: MockRule) {
    try {
      await mockSave(workspace, { ...rule, starred: !rule.starred }, rule.hash ?? "");
      await refreshLibrary();
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "星标失败", "err");
    }
  }

  async function duplicateResponse(rule: MockRule) {
    const responseId = selectedResponseId(scene, rule.ruleId);
    const response = rule.responses.find((item) => item.responseId === responseId);
    if (!response) {
      toast("先选择一份响应", "err");
      return;
    }
    const before = new Set(rule.responses.map((item) => item.responseId));
    try {
      const result = await mockSave(
        workspace,
        {
          ...rule,
          responses: [...rule.responses, { ...response, responseId: "", name: `${response.name} 副本` }],
        },
        rule.hash ?? "",
      );
      const added = result.rule.responses.find((item) => !before.has(item.responseId));
      if (added) await mockSelect(workspace, rule.ruleId, added.responseId);
      await refreshLibrary();
      toast("已复制为新响应", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复制响应失败", "err");
    }
  }

  function handleRuleAction(rule: MockRule, action: RuleAction) {
    if (action === "duplicate") void duplicateResponse(rule);
    else if (action === "delete") setDialog({ kind: "rule-delete", rule });
    else setDialog({ kind: "rule-rename", value: rule.name ?? "", rule });
  }

  async function submitDialog() {
    if (!dialog || dialogBusy) return;
    setDialogBusy(true);
    try {
      if (dialog.kind === "scene-new") {
        const name = dialog.value.trim();
        if (!name) throw new Error("请输入场景名称");
        await mockScene(workspace, "save", name);
        await mockScene(workspace, "activate", name);
        await refreshLibrary();
        toast(`已创建场景 ${name}`, "ok");
      } else if (dialog.kind === "scene-delete") {
        await mockScene(workspace, "delete", dialog.value);
        await refreshLibrary();
        toast("场景已删除", "ok");
      } else if (dialog.kind === "rule-rename") {
        const name = dialog.value.trim();
        if (!name) throw new Error("请输入规则名称");
        await mockSave(workspace, { ...dialog.rule, name }, dialog.rule.hash ?? "");
        await refreshLibrary();
        toast("规则已重命名", "ok");
      } else {
        await mockDelete(workspace, dialog.rule.ruleId);
        await refreshLibrary();
        if (selectedRuleId === dialog.rule.ruleId) setSelectedRuleId("");
        toast("规则已删除", "ok");
      }
      setDialog(null);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "操作失败", "err");
    } finally {
      setDialogBusy(false);
    }
  }

  async function mockFlow(flow: CaptureFlowSummary) {
    if (!workspace || mockingFlow || !isMockableFlow(flow)) return;
    setMockingFlow(flow.flowId);
    try {
      const result = await mockFromFlow(workspace, flow.flowId, { runCell: flow.runCell });
      await refreshLibrary();
      setSelectedRuleId(result.rule.ruleId);
      setSelectedFlowId(flow.flowId);
      setMainTab("rules");
      toast("已创建 Mock 响应,可直接修改", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "Mock 这个失败", "err");
    } finally {
      setMockingFlow("");
    }
  }

  function askVilox(flow: CaptureFlowSummary) {
    if (!workspace || !flow.flowId) return;
    const payload = askViloxPayload(
      workspace,
      flow,
      flow.deviceId ? devicesByID.get(flow.deviceId) : undefined,
    );
    try {
      window.sessionStorage.setItem(`vilox:ask:${workspace}`, JSON.stringify(payload));
    } catch {
      toast("无法把当前请求带入首页会话", "err");
      return;
    }
    navigate("overview");
  }

  async function patchField(pointer: string, value: unknown) {
    if (!selectedFlowId) throw new Error("请先选择一条请求");
    const result = await mockFromFlow(workspace, selectedFlowId, { patch: { fieldPath: pointer, value }, runCell: summary?.runCell });
    await refreshLibrary();
    toast(`已生成改字段响应 · ${result.rule.name || result.rule.match.path}`, "ok");
  }

  async function onRuleSaved() {
    setFileChanged(false);
    await refreshLibrary();
  }

  async function reloadEditor() {
    const next = await refreshLibrary();
    if (!next) return;
    setFileChanged(false);
    setEditorEpoch((value) => value + 1);
  }

  const dialogTitle = dialog
    ? {
        "scene-new": "新建场景",
        "scene-delete": "删除场景",
        "rule-rename": "重命名规则",
        "rule-delete": "删除规则",
      }[dialog.kind]
    : "";
  const dialogNeedsInput = dialog?.kind === "scene-new" || dialog?.kind === "rule-rename";
  const dialogDestructive = dialog?.kind === "scene-delete" || dialog?.kind === "rule-delete";

  return (
    <>
      <PageHeader title="抓包" />
      <div className="network-page mock-capture-page">
        {!workspace ? (
          <EmptyState
            icon={<RadioTower size={32} strokeWidth={1.75} />}
            title="选择或创建工作区后开始抓包"
            description="从左上角选择已有工作区,或新建一个。"
            action={
              <Button
                variant="primary"
                onClick={() =>
                  document.querySelector<HTMLButtonElement>(".workspace-menu .ui-menu-trigger")?.click()
                }
              >
                新建工作区
              </Button>
            }
          />
        ) : !online ? (
          <EmptyState
            icon={<RadioTower size={32} strokeWidth={1.75} />}
            title="引擎未连接"
            description="连接后才能读取和管理设备上的实时流量与 Mock 规则。"
            action={<Button size="sm" onClick={reconnect}>重新连接</Button>}
          />
        ) : (
          <div className="mock-capture-layout">

            <section className="mock-center" aria-label="流量与 Mock 规则">
              <div className="mock-topbar">
                <Tabs
                  items={[
                    { id: "traffic", label: "流量", count: visibleFlows.length },
                    { id: "rules", label: "Mock 规则", count: library?.rules.length ?? 0 },
                  ]}
                  value={mainTab}
                  onChange={(id) => {
                    const next = id as MainTab;
                    setMainTab(next);
                    if (next === "rules") setSelectedFlowId("");
                    else setSelectedRuleId("");
                  }}
                />
                <span className="mock-toolbar-spacer" />
                <span className="mock-capture-state">
                  <StatusDot
                    tone={activeCount ? "info" : "muted"}
                    label={activeCount ? `${activeCount} 台抓包中` : "未抓包"}
                  />
                </span>
                {activeCount < onlineRows.length && (
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={!onlineRows.length || Boolean(captureBusy) || !captureLease}
                    onClick={() => void startDevices(onlineRows.filter(row => !captureSession[row.key]).map(row => row.key))}
                  >
                    全部开始抓包
                  </Button>
                )}
                {activeCount > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={Boolean(captureBusy) || !captureLease}
                    onClick={() => void stopDevices(onlineRows.filter(row => captureSession[row.key]).map(row => row.key))}
                  >
                    全部停止
                  </Button>
                )}
                {libraryError && <span className="mock-inline-error">{libraryError}</span>}
                <EnvironmentTag workspace={workspace} online={online} />
                <Menu
                  ariaLabel="抓包辅助"
                  trigger={
                    <>
                      <FileJson size={14} strokeWidth={1.75} />
                      证书与场景
                      <ChevronDown size={13} strokeWidth={1.75} />
                    </>
                  }
                  items={[
                    {
                      label: caBusy ? "证书读取中..." : caFile ? fileName(caFile) : "查看 CA 证书",
                      onSelect: () => void loadCA(),
                    },
                    ...(caFile
                      ? [{ label: "复制证书路径", onSelect: () => copyText(caFile, "已复制证书路径") }]
                      : []),
                    {
                      label: `当前场景:${scene?.name ?? "读取中..."}`,
                      onSelect: () => setMainTab("rules"),
                    },
                  ]}
                />
              </div>

              {mainTab === "traffic" ? (
                <>
                  <div className="mock-flow-toolbar">
                    <label className="mock-search">
                      <Search size={14} strokeWidth={1.75} />
                      <input
                        type="search"
                        value={flowQuery}
                        placeholder="搜索 URL 或正文"
                        aria-label="搜索流量"
                        onChange={(event) => setFlowQuery(event.target.value)}
                      />
                      {flowQuery && (
                        <button type="button" aria-label="清除搜索" onClick={() => setFlowQuery("")}>
                          <X size={14} strokeWidth={1.75} />
                        </button>
                      )}
                    </label>
                    <DeviceScopePicker
                      devices={devices}
                      selectedId={filter}
                      sessions={captureSession}
                      errors={captureErrors}
                      busyDeviceIds={captureBusy ? captureBusy.split("\n") : []}
                      captureReady={Boolean(captureLease)}
                      onSelect={setDeviceFilter}
                      onStart={deviceIDs => void startDevices(deviceIDs)}
                      onStop={deviceIDs => void stopDevices(deviceIDs)}
                    />
                    {restoreTarget && (
                      <button
                        type="button"
                        className="mock-text-button"
                        title="检查并恢复当前网络上由 Vilox 设置的代理"
                        aria-label="恢复代理"
                        disabled={Boolean(captureBusy) || !captureLease}
                        onClick={() => void stopDevices([restoreTarget], true)}
                      >
                        <RefreshCw size={14} strokeWidth={1.75} />
                        <span>{captureBusy === restoreTarget ? "处理中…" : "恢复代理"}</span>
                      </button>
                    )}
                    <span className="mock-toolbar-spacer" />
                    <button
                      type="button"
                      role="switch"
                      aria-checked={includeArchive}
                      className="mock-check-toggle"
                      title="显示最近运行归档流量"
                      onClick={() => setIncludeArchive(value => !value)}
                    >
                      <span className={"mock-switch" + (includeArchive ? " is-on" : "")} aria-hidden="true">
                        <span />
                      </span>
                      运行归档
                    </button>
                    <button
                      type="button"
                      className="mock-text-button"
                      title={clearScope ? `清空 ${clearScope.name} 的实时流量；运行归档保留` : "清空全部设备的实时流量；运行归档保留"}
                      aria-label={clearScope ? "清空本设备实时流量" : "清空全部实时流量"}
                      disabled={clearingFlows || !visibleFlows.some(flow => !flow.runCell)}
                      onClick={() => void clearFlows()}
                    >
                      <Eraser size={14} strokeWidth={1.75} />
                      <span>{clearingFlows ? "清空中..." : clearScope ? "清空本设备" : "清空全部"}</span>
                    </button>
                    <button
                      type="button"
                      className="mock-icon-button"
                      title="刷新流量与设备状态"
                      aria-label="刷新流量与设备状态"
                      disabled={flowsLoading}
                      onClick={() => setFlowRevision((value) => value + 1)}
                    >
                      <RefreshCw size={14} strokeWidth={1.75} />
                    </button>
                  </div>
                  <div className="mock-flow-table-wrap">
                    {flowsError && <p className="mock-inline-error">{flowsError}</p>}
                    <table className="mock-flow-table">
                      <thead>
                        <tr>
                          <th>方法</th>
                          <th>状态</th>
                          <th>设备</th>
                          <th>Host</th>
                          <th>Path</th>
                          <th>耗时</th>
                          <th aria-label="操作" />
                        </tr>
                      </thead>
                      <tbody>
                        {visibleFlows.map((flow) => {
                          const location = flowLocation(flow.url);
                          const mockLabel = flowMockLabel(flow);
                          const rule = library ? ruleForFlow(library, flow) : null;
                          const flowDevice = flow.deviceId ? devicesByID.get(flow.deviceId) : undefined;
                          return (
                            <tr
                              key={flow.flowId}
                              className={selectedFlowId === flow.flowId ? "is-selected" : ""}
                              tabIndex={0}
                              onClick={() => {
                                setSelectedFlowId(flow.flowId);
                                setSelectedRuleId("");
                              }}
                              onKeyDown={(event) => {
                                if (event.key === "Enter" || event.key === " ") {
                                  event.preventDefault();
                                  setSelectedFlowId(flow.flowId);
                                  setSelectedRuleId("");
                                }
                              }}
                            >
                              <td>
                                <span className={"mock-method " + methodClass(flow.method)}>
                                  {flow.method}
                                </span>
                              </td>
                              <td>
                                <span className={"mock-status " + statusClass(flow.status)}>
                                  {flow.status ?? "—"}
                                </span>
                              </td>
                              <td className="mock-cell-device" title={flow.deviceId || "未归属到单台设备"}>
                                {flowDevice ? deviceName(flowDevice) : flow.deviceId ? flow.deviceId.slice(-8) : "未归属"}
                              </td>
                              <td className="mock-cell-host" title={location.host}>
                                {location.host}
                              </td>
                              <td className="mock-cell-path" title={flow.error || location.path}>
                                <span>{location.path}</span>
                                {(mockLabel || flow.runCell) && (
                                  <small>
                                    {flow.runCell ? "运行归档" : ""}
                                    {flow.runCell && mockLabel ? " · " : ""}
                                    {mockLabel}
                                    {rule ? ` · ${rule.name || rule.match.path}` : ""}
                                  </small>
                                )}
                              </td>
                              <td className="mock-cell-number">
                                {durationText(flow.durationMs)}
                              </td>
                              <td className="mock-row-actions">
                                <button
                                  type="button"
                                  className="mock-mock-this"
                                  disabled={!online || mockingFlow === flow.flowId || !isMockableFlow(flow)}
                                  onClick={(event) => {
                                    event.stopPropagation();
                                    void mockFlow(flow);
                                  }}
                                >
                                  {mockingFlow === flow.flowId ? "创建中..." : "Mock 这个"}
                                </button>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                    {!visibleFlows.length && !flowsLoading && (
                      <div className="mock-flow-empty">
                        <div className="mock-empty-badge">
                          <FileJson size={20} strokeWidth={1.5} />
                        </div>
                        <strong>
                          {activeQuery
                            ? "没有匹配的流量"
                            : activeCount
                              ? "等待请求"
                              : "尚未开始抓包"}
                        </strong>
                        <span>
                          {activeQuery
                            ? "搜索会同时匹配 URL 和请求、响应正文。"
                            : activeCount
                              ? "设备上的请求会自动出现在这里,不需要手动刷新。"
                              : "在上方点「开始」接管单台设备,或点「全部开始抓包」。"}
                        </span>
                      </div>
                    )}
                    {flowsLoading && !visibleFlows.length && (
                      <div className="mock-detail-skeleton">
                        <Skeleton lines={3} />
                      </div>
                    )}
                  </div>
                  <footer className="mock-flow-foot">
                    <span>{visibleFlows.length ? `${visibleFlows.length} 条请求` : "0 条请求"}</span>
                    <span>悬停请求行,点“Mock 这个”创建规则</span>
                  </footer>
                </>
              ) : (
                <>
                  {library ? (
                    <>
                      <MockSceneBar
                        library={library}
                        query={ruleQuery}
                        onlyEnabled={onlyEnabled}
                        onQuery={setRuleQuery}
                        onOnlyEnabled={setOnlyEnabled}
                        onActivate={(name) => void activateScene(name)}
                        onNew={() =>
                          setDialog({
                            kind: "scene-new",
                            value: `场景 ${(library.scenes.length || 0) + 1}`,
                          })
                        }
                        onDelete={(name) => setDialog({ kind: "scene-delete", value: name })}
                        onPauseAll={() => void pauseOrResumeAll()}
                        onResumeAll={() => void pauseOrResumeAll()}
                      />
                      <div className="mock-rule-list-scroll">
                        <MockRuleList
                          library={library}
                          query={ruleQuery}
                          onlyEnabled={onlyEnabled}
                          selectedRuleId={selectedRuleId}
                          onSelect={(ruleId) => {
                            setSelectedRuleId(ruleId);
                            setSelectedFlowId("");
                          }}
                          onToggleRule={(rule, enabled) => void toggleRule(rule, enabled)}
                          onResponse={(rule, responseId) => void selectResponse(rule, responseId)}
                          onStar={(rule) => void starRule(rule)}
                          onAction={handleRuleAction}
                        />
                      </div>
                    </>
                  ) : (
                    <div className="mock-flow-empty">
                      <FileJson size={28} strokeWidth={1.5} />
                      <strong>正在读取 Mock 规则</strong>
                      <span>{libraryError || "规则来自工作区的 mocks/ 目录。"}</span>
                    </div>
                  )}
                </>
              )}
            </section>

            {detailOpen && (
              <div className="mock-detail-scrim" onClick={closeDetail} />
            )}
            <aside
              className={"mock-right" + (detailOpen ? " is-open" : "")}
              style={{ width: detailOpen ? detailPanel.width : 0 }}
              aria-label="详情与规则编辑"
              aria-hidden={!detailOpen}
            >
              {detailOpen && (
                <ResizeHandle handleProps={detailPanel.handleProps} dragging={detailPanel.dragging} />
              )}
              {detailOpen && (
                <button
                  type="button"
                  className="mock-detail-close"
                  aria-label="关闭详情"
                  onClick={closeDetail}
                >
                  <X size={15} strokeWidth={1.75} />
                </button>
              )}
              {selectedRule && library ? (
                <MockRuleEditor
                  key={`${selectedRule.ruleId}:${editorEpoch}`}
                  rule={selectedRule}
                  workspace={workspace}
                  online={online}
                  fileChanged={fileChanged}
                  onReload={() => void reloadEditor()}
                  onFileChanged={() => setFileChanged(true)}
                  onSaved={onRuleSaved}
                  onClose={() => setSelectedRuleId("")}
                />
              ) : summary ? (
                <>
                <div
                  style={{
                    display: "flex",
                    flexWrap: "wrap",
                    alignItems: "center",
                    justifyContent: "flex-end",
                    gap: "var(--s1)",
                    flex: "0 0 auto",
                    minWidth: 0,
                    padding: "8px 40px 0 10px",
                  }}
                >
                  {summary.runCell && (
                    <button type="button" className="mock-text-button" onClick={() => openRun(summary.runCell!.runId)}>
                      查看来源运行
                    </button>
                  )}
                  <Button
                    size="sm"
                    variant="secondary"
                    icon={<MessageCircleQuestion size={16} strokeWidth={1.75} />}
                    onClick={() => askVilox(summary)}
                  >
                    问 Vilox
                  </Button>
                  <PluginActions
                    placement="network.flow"
                    context={{
                      method: summary.method,
                      host: flowLocation(summary.url).host,
                      statusCode: summary.status,
                    }}
                  />
                </div>
                <FlowInspector
                  key={`${summary.flowId}:${summary.lifecycle ?? "closed"}`}
                  summary={summary}
                  workspace={workspace}
                  online={online}
                  runCell={summary.runCell}
                  library={library}
                  mocking={mockingFlow === summary.flowId}
                  onMock={() => void mockFlow(summary)}
                  onPatchField={patchField}
                />
                </>
              ) : null}
            </aside>
          </div>
        )}
      </div>
      <Dialog
        open={!!dialog}
        onClose={() => !dialogBusy && setDialog(null)}
        title={dialogTitle}
        footer={
          <>
            <Button size="sm" disabled={dialogBusy} onClick={() => setDialog(null)}>
              取消
            </Button>
            <Button
              size="sm"
              variant={dialogDestructive ? "danger" : "primary"}
              disabled={
                dialogBusy ||
                (dialogNeedsInput && !!dialog && "value" in dialog && !dialog.value.trim())
              }
              onClick={() => void submitDialog()}
            >
              {dialogBusy ? "处理中..." : dialogDestructive ? "删除" : "保存"}
            </Button>
          </>
        }
      >
        {dialog?.kind === "rule-delete" ? (
          <p>删除“{dialog.rule.name || dialog.rule.match.path}”及它的全部响应?此操作会立即生效。</p>
        ) : dialog?.kind === "scene-delete" ? (
          <p>删除场景“{dialog.value}”?当前规则和响应不会被删除。</p>
        ) : (
          <label className="mock-dialog-field">
            <span>{dialog?.kind === "scene-new" ? "场景名称" : "规则名称"}</span>
            <input
              autoFocus
              value={dialog && "value" in dialog ? dialog.value : ""}
              onChange={(event) =>
                dialog &&
                "value" in dialog &&
                setDialog({ ...dialog, value: event.target.value })
              }
              onKeyDown={(event) => {
                if (event.key === "Enter") void submitDialog();
              }}
            />
          </label>
        )}
      </Dialog>
    </>
  );
}

export function Network() {
  const { workspace, devices, online, route, subscribeEngineEvents, reconnect, openRun, navigate } = useStudio();
  const restore = flowRestoreFromHash(window.location.hash);
  return (
    <CapturePage
      key={workspace}
      workspace={workspace}
      devices={devices}
      deviceId={route.deviceId}
      restoreFlowId={restore.flowId}
      restoreArchive={restore.archive}
      online={online}
      reconnect={reconnect}
      openRun={openRun}
      navigate={navigate}
      subscribeEngineEvents={subscribeEngineEvents}
    />
  );
}
