import { useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronDown,
  Eraser,
  FileJson,
  MessageCircleQuestion,
  RadioTower,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { call, callWithCursor, outcomeUnknown, removesRunArchives, StudioError } from "../bridge";
import type { CaptureOwner, MockRule } from "../generated/protocol";
import type { DeviceView, WorkspaceView } from "../studio-state";
import { deviceName } from "../device-display";
import { useStudio } from "../StudioContext";
import { Button, Dialog, EmptyState, Menu, PageHeader, Skeleton, StatusDot, Tabs, toast } from "../ui";
import { ResizeHandle, usePanelResize } from "../resizable";
import { byteText, durationText, flowLocation, flowMockLabel, methodClass, mockUnavailableReason } from "../network-inspection";
import { fileName } from "../report-download";
import { DeviceScopePicker } from "./capture/DeviceScopePicker";
import { askViloxPayload, flowRestoreFromHash } from "./capture/askVilox";
import {
  captureErrorMessage,
  clearErrorMessage,
  displayWorkspaceIds,
  workspaceLabels,
} from "./capture/session";
import { EnvironmentTag } from "./mock/EnvironmentTag";
import { FlowInspector } from "./mock/FlowInspector";
import { MockRuleEditor, type FinishRuleEdit } from "./mock/MockRuleEditor";
import { MockRuleList, MockSceneBar, type RuleAction } from "./mock/MockRuleList";
import { activeScene, reviewedSelection, ruleForFlow, selectedResponseId } from "./mock/model";
import { PluginActions } from "./plugins/PluginActions";
import {
  captureCA,
  captureFlows,
  mockFromFlow,
  type CaptureCA,
  type CaptureFlowSummary,
  type MockList,
} from "./mock/rpc";
import "../styles/network.css";

type MainTab = "traffic" | "rules";

let pendingCapture = Promise.resolve();

type DialogState =
  | { kind: "scene-new"; value: string; appName: string }
  | { kind: "scene-delete"; value: string; appName: string }
  | { kind: "rule-rename"; value: string; rule: MockRule; appName: string }
  | { kind: "rule-delete"; rule: MockRule; appName: string };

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

function errorMessage(reason: unknown, fallback: string) {
  return reason instanceof Error ? reason.message : fallback;
}

export default function CapturePage({
  workspace,
  workspaceInfo,
  workspaces,
  devices,
  deviceId,
  restoreFlowId,
  restoreArchive,
  online,
  reconnect,
  navigate,
  subscribeEngineEvents,
}: {
  workspace: string;
  workspaceInfo?: WorkspaceView;
  workspaces: WorkspaceView[];
  devices: DeviceView[];
  deviceId?: string;
  restoreFlowId?: string;
  restoreArchive?: boolean;
  online: boolean;
  reconnect: () => void;
  navigate: ReturnType<typeof useStudio>["navigate"];
  subscribeEngineEvents: ReturnType<typeof useStudio>["subscribeEngineEvents"];
}) {
  const [view, setView] = useState<{ tab: MainTab; flowId?: string; ruleId?: string }>({ tab: "traffic" });
  const { tab: mainTab, flowId: selectedFlowId, ruleId: selectedRuleId } = view;
  const [library, setLibrary] = useState<MockList | null>(null);
  const [libraryError, setLibraryError] = useState("");
  const finishRuleEdit = useRef<FinishRuleEdit>(null);
  const [deviceFilter, setDeviceFilter] = useState(deviceId ?? "");
  const [flowQuery, setFlowQuery] = useState("");
  const [activeQuery, setActiveQuery] = useState("");
  const [flows, setFlows] = useState<CaptureFlowSummary[]>([]);
  const [flowsError, setFlowsError] = useState("");
  const [flowsLoading, setFlowsLoading] = useState(false);
  const [flowRevision, setFlowRevision] = useState(0);
  const [mockingFlowId, setMockingFlowId] = useState("");
  const [ruleQuery, setRuleQuery] = useState("");
  const [onlyEnabled, setOnlyEnabled] = useState(false);
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [dialogBusy, setDialogBusy] = useState(false);
  const [owners, setOwners] = useState<Record<string, CaptureOwner>>({});
  const [captureErrors, setCaptureErrors] = useState<Record<string, string>>({});
  const [lease, setLease] = useState("");
  const [captureBusy, setCaptureBusy] = useState("");
  const [ca, setCA] = useState<CaptureCA | null>(null);
  const [caBusy, setCABusy] = useState(false);
  const [clearingFlows, setClearingFlows] = useState(false);
  const [includeArchive, setIncludeArchive] = useState(Boolean(restoreArchive));
  const flowEpoch = useRef(0);
  const libraryEpoch = useRef(0);
  const sceneBusy = useRef(false);
  const restoredFlow = useRef("");
  const stream = useRef<{ stream: EventSource; sessionId: string } | null>(null);
  const workspaceRef = useRef(workspace);
  const detailPanel = usePanelResize({
    storageKey: "vilox:panel:network:right",
    defaultWidth: 440,
    min: 340,
    max: 640,
    side: "right",
  });

  const labels = useMemo(() => workspaceLabels(workspaces), [workspaces]);
  const labelsRef = useRef(labels);
  labelsRef.current = labels;
  const workspaceName = labels.get(workspace) || workspaceInfo?.name?.trim() || "当前工作区";
  const devicesByID = useMemo(() => new Map(devices.map(device => [device.deviceId, device])), [devices]);

  const rows = devices.map(device => ({
    key: device.deviceId,
    online: device.connection !== "offline",
  }));
  const filter = rows.some(row => row.key === deviceFilter) ? deviceFilter : "";
  const visibleFlows = useMemo(
    () => flows.filter(flow => !filter || flow.deviceId === filter),
    [filter, flows],
  );
  const scene = library ? activeScene(library) : null;
  const selectedRule = library?.rules.find(rule => rule.ruleId === selectedRuleId) ?? null;
  const selectedFlow = visibleFlows.find(flow => flow.flowId === selectedFlowId) ?? null;
  const detailOpen = Boolean(selectedRule || selectedFlow);
  const caFile = ca?.file ?? "";
  const onlineRows = rows.filter(row => row.online);
  const clearScope = filter ? rows.find(row => row.key === filter) : null;
  const clearDevice = filter ? devicesByID.get(filter) : undefined;

  const stoppableIds = Object.keys(owners).filter(id => owners[id].canStop);
  const startableRows = onlineRows.filter(row => !owners[row.key]);
  const captureLease = Boolean(lease);
  const currentOwnerCount = Object.values(owners)
    .filter(owner => owner.workspaceId === workspace && !owner.pending).length;
  const externalOwnerCount = Object.values(owners)
    .filter(owner => owner.workspaceId !== workspace).length;
  const restoreTarget =
    clearScope &&
    clearScope.online &&
    clearDevice &&
    !owners[filter] &&
    (clearDevice.platform === "android" || clearDevice.kind === "physical")
      ? filter
      : "";

  function closeStream(current: EventSource) {
    current.onerror = null;
    current.close();
  }

  useEffect(() => {
    if (!workspace || !online) {
      setLease("");
      setOwners({});
      return;
    }
    const sessionId = crypto.randomUUID();
    const current = new EventSource(
      "/__vilox/events?workspace=" + encodeURIComponent(workspace) + "&captureSession=" + encodeURIComponent(sessionId),
    );
    stream.current = { stream: current, sessionId };
    setLease("");
    setOwners({});
    setCaptureErrors(currentErrors => (Object.keys(currentErrors).length ? {} : currentErrors));
    current.addEventListener("capture.owners", event => {
      if (stream.current?.stream !== current) return;
      setOwners(JSON.parse((event as MessageEvent<string>).data) as Record<string, CaptureOwner>);
      setLease(sessionId);
    });
    current.onerror = () => {
      if (stream.current?.stream !== current) return;
      closeStream(current);
      stream.current = null;
      setLease("");
      setOwners({});
      toast("抓包连接已断开，请重新进入抓包页", "err");
    };
    return () => {
      if (stream.current?.stream === current) {
        closeStream(current);
        stream.current = null;
      } else {
        closeStream(current);
      }
    };
  }, [online, workspace]);

  function closeDetail() {
    setView(current => ({ ...current, flowId: undefined }));
  }

  useEffect(() => {
    if (!selectedFlow || selectedRule || dialog) return;
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      const target = event.target as HTMLElement | null;
      if (document.querySelector(".mock-field-editor, [aria-modal=true]")) return;
      if (target?.closest(".code-editor-search")) return;
      closeDetail();
    }
    document.addEventListener("keydown", closeOnEscape);
    return () => document.removeEventListener("keydown", closeOnEscape);
  }, [dialog, selectedFlow, selectedRule]);

  useEffect(() => {
    workspaceRef.current = online ? workspace : "";
    if (!workspace || !online) {
      libraryEpoch.current += 1;
      setLibrary(null);
      setLibraryError("");
      return;
    }
    setLibraryError("");
    void refreshLibrary(true);
    return () => {
      workspaceRef.current = "";
      libraryEpoch.current += 1;
    };
  }, [online, workspace]);

  async function refreshLibrary(quiet = false) {
    if (!workspace || !online || workspace !== workspaceRef.current) return null;
    const request = ++libraryEpoch.current;
    try {
      const value = await call("mock.list", workspace);
      if (request !== libraryEpoch.current) return null;
      setLibrary(value);
      setLibraryError("");
      return value;
    } catch (reason) {
      if (request !== libraryEpoch.current) return null;
      const message = displayWorkspaceIds(errorMessage(reason, "Mock 规则读取失败"), labelsRef.current);
      setLibraryError(message);
      if (!quiet) toast(message, "err");
      return null;
    }
  }

  useEffect(() => {
    const timer = window.setTimeout(() => setActiveQuery(flowQuery.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [flowQuery]);

  useEffect(() => {
    if (!workspace || !online) {
      flowEpoch.current += 1;
      setFlows([]);
      setFlowsError("");
      setFlowsLoading(false);
      return;
    }
    let cancelled = false;
    let querying = false;
    let changed = false;
    let timer = 0;
    let refreshHistory = includeArchive;
    let historyError = "";
    let archived = new Map<string, CaptureFlowSummary>();

    function schedule() {
      changed = true;
      if (cancelled || querying || timer) return;
      timer = window.setTimeout(() => {
        timer = 0;
        changed = false;
        void load();
      }, 100);
    }

    async function load() {
      querying = true;
      const requestEpoch = flowEpoch.current;
      const history = refreshHistory;
      refreshHistory = false;
      try {
        const next = await captureFlows(workspace, activeQuery, history);
        if (cancelled || requestEpoch !== flowEpoch.current) return;
        if (history) {
          historyError = "";
          archived = new Map(next.filter(flow => flow.runCell).map(flow => [flow.flowId, flow]));
        }
        // A live snapshot includes open requests and evictions. Keep archived
        // copies for their runCell pointers when the same flow is still live.
        const rows = history || !archived.size
          ? next
          : [...archived.values(), ...next.filter(flow => !archived.has(flow.flowId))];
        setFlows(rows.sort(flowOrder));
        setView(current => current.flowId && !rows.some(row => row.flowId === current.flowId)
          ? { ...current, flowId: undefined } : current);
        setFlowsError(historyError);
      } catch (reason) {
        if (!cancelled && requestEpoch === flowEpoch.current) {
          const message = displayWorkspaceIds(errorMessage(reason, "流量读取失败"), labelsRef.current);
          if (history) historyError = message;
          setFlowsError(message);
        }
      } finally {
        querying = false;
        if (!cancelled) {
          setFlowsLoading(false);
          if (changed) schedule();
        }
      }
    }

    const unsubscribe = subscribeEngineEvents(event => {
      if (event.workspaceId && event.workspaceId !== workspace) return;
      const status = (event.data as { status?: string } | undefined)?.status;
      const historyChanged = includeArchive && (
        removesRunArchives(event.kind)
        || (event.kind === "run.updated" && status && status !== "running" && status !== "queued")
      );
      if (event.kind === "engine.events.gap" || historyChanged) refreshHistory = includeArchive;
      if (event.kind === "capture.flow" || event.kind === "engine.events.gap" || historyChanged) schedule();
    });
    setFlowsLoading(true);
    void load();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      unsubscribe();
    };
  }, [activeQuery, flowRevision, includeArchive, online, subscribeEngineEvents, workspace]);

  useEffect(() => {
    function refreshOnFocus() {
      setFlowRevision(value => value + 1);
    }
    window.addEventListener("focus", refreshOnFocus);
    return () => window.removeEventListener("focus", refreshOnFocus);
  }, []);

  useEffect(() => {
    setDeviceFilter(deviceId ?? "");
  }, [deviceId]);

  useEffect(() => {
    closeDetail();
  }, [deviceFilter]);

  useEffect(() => {
    if (!restoreFlowId || restoredFlow.current === restoreFlowId || flowsLoading || !flows.length || selectedRuleId) return;
    const match = visibleFlows.find(flow => flow.flowId === restoreFlowId);
    if (!match) return;
    restoredFlow.current = restoreFlowId;
    setView(current => ({ ...current, flowId: match.flowId }));
  }, [flows.length, flowsLoading, restoreFlowId, visibleFlows, selectedRuleId]);

  function messageOf(reason: unknown, fallback: string) {
    return displayWorkspaceIds(errorMessage(reason, fallback), labels);
  }

  async function startDevices(deviceIds: string[]) {
    if (!workspace || !online || !lease) return;
    const sessionId = lease;
    const eligible = deviceIds.filter(id => !owners[id]);
    if (!eligible.length) return;
    setCaptureBusy(eligible.slice().sort().join("\n"));
    try {
      await (pendingCapture = pendingCapture.then(async () => {
        if (stream.current?.sessionId !== sessionId) return;
        setCaptureErrors(current => {
          const next = { ...current };
          for (const id of eligible) delete next[id];
          return next;
        });
        const results = await Promise.allSettled(
          eligible.map(id => call("capture.start", workspace, { deviceId: id, studioSessionId: sessionId })),
        );
        if (stream.current?.sessionId !== sessionId) return;
        const errors: Record<string, string> = {};
        results.forEach((result, index) => {
          if (result.status === "fulfilled") return;
          const id = eligible[index];
          errors[id] = captureErrorMessage(
            result.reason,
            devicesByID.get(id),
            workspaces,
            labels,
            "抓包启动失败",
            workspace,
          );
        });
        setCaptureErrors(current => ({ ...current, ...errors }));
      }));
    } finally {
      setCaptureBusy("");
    }
  }

  async function stopDevices(deviceIds: string[], restore = false) {
    if (!workspace || !online || !lease || !deviceIds.length) return;
    const sessionId = lease;
    const failureLabel = restore ? "恢复代理失败" : "停止抓包失败";
    const targets: string[] = [];
    const failures: string[] = [];
    for (const id of deviceIds) {
      if (owners[id]?.canStop) {
        targets.push(id);
        continue;
      }
      const owner = owners[id];
      if (owner) {
        failures.push(`${deviceName(devicesByID.get(id))} · 由「${labels.get(owner.workspaceId) ?? "其他工作区"}」占用，本页不能停止`);
        continue;
      }
      if (restore) targets.push(id);
    }
    if (!targets.length) {
      if (failures.length) toast(`${failureLabel}：${failures.join("；")}`, "err");
      return;
    }
    setCaptureBusy(targets.slice().sort().join("\n"));
    try {
      await (pendingCapture = pendingCapture.then(async () => {
        if (stream.current?.sessionId !== sessionId) return;
        await Promise.all(targets.map(async id => {
          try {
            await call("capture.stop", workspace, { deviceId: id, studioSessionId: sessionId });
            if (stream.current?.sessionId !== sessionId) return;
            setCaptureErrors(current => {
              if (!(id in current)) return current;
              const next = { ...current };
              delete next[id];
              return next;
            });
          } catch (reason) {
            if (stream.current?.sessionId !== sessionId) return;
            const device = devicesByID.get(id);
            const message = captureErrorMessage(
              reason,
              device,
              workspaces,
              labels,
              failureLabel,
              workspace,
            );
            failures.push(`${device ? deviceName(device) : "设备"} · ${message}`);
            setCaptureErrors(current => ({ ...current, [id]: message }));
          }
        }));
      }));
    } finally {
      setCaptureBusy("");
    }
    if (stream.current?.sessionId !== sessionId) return;
    if (failures.length) {
      toast(`${failureLabel} ${failures.join("；")}`, "err");
    } else {
      toast(restore ? "已检查当前网络的代理记录" : "已停止抓包", "ok");
    }
  }

  async function clearFlows() {
    if (!workspace || !online || clearingFlows) return;
    const targetDevice = filter || undefined;
    setClearingFlows(true);
    try {
      await call("capture.clear", workspace, { deviceId: targetDevice });
      flowEpoch.current += 1;
      setFlows(current => current.filter(flow =>
        flow.runCell || Boolean(targetDevice && flow.deviceId !== targetDevice),
      ));
      setView(current => current === view ? { ...current, flowId: undefined } : current);
      setFlowsError("");
      setFlowRevision(value => value + 1);
      toast(targetDevice ? "已清空本设备实时流量，运行归档保留" : "已清空全部实时流量，运行归档保留", "ok");
    } catch (reason) {
      toast(clearErrorMessage(reason, labels), "err");
    } finally {
      setClearingFlows(false);
    }
  }

  async function loadCA() {
    if (!workspace || !online || caBusy) return;
    const requestedWorkspace = workspace;
    setCABusy(true);
    try {
      const value = await captureCA(requestedWorkspace);
      if (workspaceRef.current === requestedWorkspace) setCA(value);
    } catch (reason) {
      toast(messageOf(reason, "证书读取失败"), "err");
    } finally {
      setCABusy(false);
    }
  }

  // mock.select applies to the active scene. Do not switch that scene
  // from this page while a selection request is waiting for its receipt.
  async function editScene(change: () => Promise<void>) {
    if (sceneBusy.current) {
      toast("场景正在更新，请稍候", "err");
      return;
    }
    sceneBusy.current = true;
    try {
      await change();
    } finally {
      sceneBusy.current = false;
    }
  }

  async function activateScene(name: string) {
    if (!workspace || !library || name === scene?.name) return;
    try {
      await call("mock.scene", workspace, { action: "activate", name });
      if (await refreshLibrary()) toast("已切换场景", "ok");
    } catch (reason) {
      toast(messageOf(reason, "切换场景失败"), "err");
      await refreshLibrary();
    }
  }

  async function pauseOrResumeAll() {
    if (!workspace || !scene) return;
    try {
      await call("mock.scene", workspace, {
        action: scene.paused ? "resume" : "pause", name: scene.name, sceneId: scene.sceneId,
      });
      if (await refreshLibrary()) toast(scene.paused ? "已按原选择恢复场景" : "已暂停全部规则", "ok");
    } catch (reason) {
      if (reason instanceof StudioError && reason.code === "MOCK_SCENE_CHANGED") {
        await refreshLibrary();
        toast("当前场景已切换，请核对场景", "err");
      } else {
        toast(messageOf(reason, "切换规则失败"), "err");
      }
    }
  }

  async function selectResponse(rule: MockRule, responseId: string | null, message?: string) {
    // mock.select targets the server's current scene. Check the displayed
    // selection and rule against the latest list before issuing the write.
    const latest = await refreshLibrary();
    if (!latest) return;
    const current = activeScene(latest);
    if (!current || current.sceneId !== scene?.sceneId ||
        selectedResponseId(current, rule.ruleId) !== selectedResponseId(scene, rule.ruleId) ||
        !latest.rules.some(item => item.ruleId === rule.ruleId && item.hash === rule.hash)) {
      toast("规则或场景已变化，请核对当前选择", "err");
      return;
    }
    try {
      const reviewed = await reviewedSelection(current, rule);
      if (workspaceRef.current !== workspace) return;
      const { result } = await callWithCursor<"mock.select">(
        ["mock.select", workspace, { ruleId: rule.ruleId, responseId }], undefined, reviewed,
      );
      const refreshed = await refreshLibrary();
      if (!refreshed) return;
      if (result?.sceneId && result.sceneId !== current.sceneId) {
        toast(`响应已写入场景“${result.name}”，请核对该场景`, "err");
      } else if (message) toast(message, "ok");
    } catch (reason) {
      if (workspaceRef.current !== workspace) return;
      if (reason instanceof StudioError && reason.code === "MOCK_SCENE_CHANGED") {
        toast("场景或规则已变化，请核对当前选择", "err");
        await refreshLibrary(true);
      } else if (outcomeUnknown(reason)) {
        toast("未收到选择回执，请核对当前场景和响应", "err");
        await refreshLibrary(true);
      } else {
        toast(messageOf(reason, "选择响应失败"), "err");
      }
    }
  }

  function toggleRule(rule: MockRule, enabled: boolean) {
    const responseId = enabled ? rule.responses[0]?.responseId : null;
    if (responseId === undefined) {
      toast("这条规则还没有响应", "err");
      return;
    }
    const name = rule.name || rule.match.path;
    const message = scene?.paused ? `已更新 ${name}，场景已暂停` : enabled ? `已开启 ${name}` : `已暂停 ${name}`;
    void editScene(() => selectResponse(rule, responseId, message));
  }

  async function saveRule(rule: MockRule, expectedHash = rule.hash ?? "") {
    const result = await call("mock.save", workspace, {
      rule: { ...rule }, ...(expectedHash ? { expectedHash } : {}),
    });
    // The write receipt is authoritative even if refreshing the list fails.
    setLibrary(current => current && ({
      ...current,
      rules: current.rules.map(item =>
        item.ruleId === rule.ruleId && (item.hash ?? "") === expectedHash ? result.rule : item),
    }));
    return result;
  }

  async function starRule(rule: MockRule) {
    if (!workspace) return;
    try {
      await saveRule({ ...rule, starred: !rule.starred });
      await refreshLibrary();
    } catch (reason) {
      toast(messageOf(reason, "星标失败"), "err");
    }
  }

  async function duplicateResponse(rule: MockRule) {
    if (!workspace) return;
    const responseId = selectedResponseId(scene, rule.ruleId);
    const response = rule.responses.find(item => item.responseId === responseId);
    if (!response) {
      toast("先选择一份响应", "err");
      return;
    }
    const before = new Set(rule.responses.map(item => item.responseId));
    try {
      const result = await saveRule({
        ...rule,
        responses: [...rule.responses, { ...response, responseId: "", name: `${response.name} 副本` }],
      });
      const added = result.rule.responses.find(item => !before.has(item.responseId));
      if (workspaceRef.current !== workspace) return;
      if (!added || sceneBusy.current) {
        if (await refreshLibrary()) toast("规则或场景已变化，请核对已保存的副本", "err");
        return;
      }
      await editScene(() => selectResponse({ ...result.rule, hash: result.hash }, added.responseId, "已复制为新响应"));
    } catch (reason) {
      toast(messageOf(reason, "复制响应失败"), "err");
    }
  }

  function withSavedRule(rule: MockRule, action: (current: MockRule) => void) {
    if (rule.ruleId === selectedRuleId && finishRuleEdit.current) {
      finishRuleEdit.current(action);
    } else {
      action(rule);
    }
  }

  function handleRuleAction(rule: MockRule, action: RuleAction) {
    if (action === "duplicate") void duplicateResponse(rule);
    else if (action === "delete") {
      setDialog({ kind: "rule-delete", rule, appName: workspaceName });
    } else {
      setDialog({ kind: "rule-rename", value: rule.name ?? "", rule, appName: workspaceName });
    }
  }

  async function submitDialog() {
    if (!workspace || !dialog || dialogBusy) return;
    setDialogBusy(true);
    try {
      let message: string;
      if (dialog.kind === "scene-new") {
        const name = dialog.value.trim();
        if (!name) throw new Error("请输入场景名称");
        await call("mock.scene", workspace, { action: "save", name });
        if (workspaceRef.current !== workspace) return;
        await call("mock.scene", workspace, { action: "activate", name });
        message = `已创建场景 ${name}`;
      } else if (dialog.kind === "scene-delete") {
        await call("mock.scene", workspace, { action: "delete", name: dialog.value });
        message = "场景已删除";
      } else if (dialog.kind === "rule-rename") {
        const name = dialog.value.trim();
        if (!name) throw new Error("请输入规则名称");
        await saveRule({ ...dialog.rule, name });
        message = "规则已重命名";
      } else {
        await call("mock.delete", workspace, { ruleId: dialog.rule.ruleId, expectedHash: dialog.rule.hash });
        setView(current => current.ruleId === dialog.rule.ruleId ? { ...current, ruleId: undefined } : current);
        message = "规则已删除";
      }
      if (await refreshLibrary()) toast(message, "ok");
      setDialog(null);
    } catch (reason) {
      toast(messageOf(reason, "操作失败"), "err");
      if (dialog.kind === "scene-new" || dialog.kind === "scene-delete") await refreshLibrary();
    } finally {
      setDialogBusy(false);
    }
  }

  async function mockFlow(flow: CaptureFlowSummary) {
    if (!workspace || !online || mockingFlowId || mockUnavailableReason(flow)) return;
    setMockingFlowId(flow.flowId);
    try {
      const result = await mockFromFlow(workspace, flow.flowId, { runCell: flow.runCell });
      if (!await refreshLibrary()) return;
      // Only the view that requested creation may open its result.
      setView(current => current === view
        ? { tab: "rules", ruleId: result.rule.ruleId, flowId: flow.flowId } : current);
      toast("已创建 Mock 响应", "ok");
    } catch (reason) {
      toast(messageOf(reason, "Mock 这个失败"), "err");
    } finally {
      setMockingFlowId("");
    }
  }

  function askVilox(flow: CaptureFlowSummary) {
    if (workspaceInfo?.agentDisabled || !workspace || !flow.flowId) return;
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
    navigate("overview", { workspaceId: workspace });
  }

  async function patchField(pointer: string, value: unknown) {
    if (!workspace || !selectedFlow) throw new Error("请先选择一条请求");
    const result = await mockFromFlow(workspace, selectedFlow.flowId, {
      patch: { fieldPath: pointer, value },
      runCell: selectedFlow.runCell,
    });
    if (await refreshLibrary()) toast(`已生成改字段响应 · ${result.rule.name || result.rule.match.path}`, "ok");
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
        {!online ? (
          <EmptyState
            icon={<RadioTower size={32} strokeWidth={1.75} />}
            title="引擎未连接"
            description="连接后才能读取和管理设备上的实时流量与 Mock 规则。"
            action={<Button size="sm" onClick={reconnect}>重新连接</Button>}
          />
        ) : !workspace ? (
          <EmptyState
            icon={<RadioTower size={32} strokeWidth={1.75} />}
            title="还没有可抓包的应用"
            description="先接入应用目录并配置包名，再回到这里在设备上抓包、切换环境和管理 Mock 规则。"
            action={
              <Button
                variant="primary"
                onClick={() => navigate("settings", { settingsTab: "workspace", workspaceId: "" })}
              >
                管理应用
              </Button>
            }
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
                  onChange={id => {
                    const next = id as MainTab;
                    const switchTab = () => setView(current => next === "rules"
                      ? { tab: next, ruleId: current.ruleId } : { tab: next, flowId: current.flowId });
                    if (next === "traffic" && finishRuleEdit.current) finishRuleEdit.current(switchTab);
                    else switchTab();
                  }}
                />
                <span className="mock-toolbar-spacer" />
                <span
                  className="mock-capture-state"
                  title={externalOwnerCount
                    ? `${externalOwnerCount} 台设备正由其他工作区占用`
                    : undefined}
                >
                  <StatusDot
                    tone={currentOwnerCount ? "info" : "muted"}
                    label={currentOwnerCount ? `${currentOwnerCount} 台抓包中` : "未抓包"}
                  />
                </span>
                <span
                  className="mock-env"
                  title={`工作区「${workspaceName}」的全部应用共用抓包、网络环境和 Mock 规则`}
                  style={{ maxWidth: 200, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", color: "var(--text-muted)", fontSize: 11 }}
                >
                  工作区 · {workspaceName}
                </span>
                {startableRows.length > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    title={`为「${workspaceName}」在空闲设备上开始抓包`}
                    disabled={!onlineRows.length || Boolean(captureBusy) || !captureLease}
                    onClick={() => void startDevices(startableRows.map(row => row.key))}
                  >
                    全部开始抓包
                  </Button>
                )}
                {stoppableIds.length > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    title="停止本页可管理的抓包并恢复待清理代理"
                    disabled={Boolean(captureBusy)}
                    onClick={() => void stopDevices(stoppableIds)}
                  >
                    全部停止
                  </Button>
                )}
                {libraryError && (
                  <>
                    <span role="alert" className="mock-inline-error">{libraryError}</span>
                    <Button size="sm" onClick={() => void refreshLibrary()}>刷新规则</Button>
                  </>
                )}
                <EnvironmentTag workspace={workspace} appName={workspaceName} online={online} />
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
                      label: `当前场景 · ${libraryError ? "待刷新" : scene?.name ?? "读取中..."}`,
                      onSelect: () => setView({ ...view, tab: "rules" }),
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
                        onChange={event => setFlowQuery(event.target.value)}
                      />
                      {flowQuery && (
                        <button type="button" aria-label="清除搜索" onClick={() => setFlowQuery("")}>
                          <X size={14} strokeWidth={1.75} />
                        </button>
                      )}
                    </label>
                    <DeviceScopePicker
                      devices={devices}
                      owners={owners}
                      currentWorkspace={workspace}
                      selectedId={filter}
                      errors={captureErrors}
                      busyDeviceIds={captureBusy ? captureBusy.split("\n") : []}
                      captureReady={captureLease}
                      workspaceName={workspaceName}
                      labels={labels}
                      onSelect={setDeviceFilter}
                      onStart={deviceIds => void startDevices(deviceIds)}
                      onStop={deviceIds => void stopDevices(deviceIds)}
                    />
                    {restoreTarget && (
                      <button
                        type="button"
                        className="mock-text-button"
                        title={`按「${workspaceName}」检查并恢复当前网络上由 Vilox 设置的代理`}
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
                      title={clearScope && clearDevice
                        ? `清空 ${deviceName(clearDevice)} 在当前工作区中的实时流量；运行归档保留`
                        : "清空当前工作区的实时流量，保留运行归档"}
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
                      onClick={() => setFlowRevision(value => value + 1)}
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
                          <th>大小</th>
                          <th aria-label="操作" />
                        </tr>
                      </thead>
                      <tbody>
                        {visibleFlows.map(flow => {
                          const disabledReason = !online ? "引擎未连接" : mockingFlowId ? "正在创建 Mock" : mockUnavailableReason(flow);
                          const location = flowLocation(flow.url);
                          const mockLabel = flowMockLabel(flow);
                          const rule = library ? ruleForFlow(library, flow) : null;
                          const flowDevice = flow.deviceId ? devicesByID.get(flow.deviceId) : undefined;
                          return (
                            <tr
                              key={flow.flowId}
                              className={selectedFlowId === flow.flowId ? "is-selected" : ""}
                              tabIndex={0}
                              onClick={() => setView({ tab: "traffic", flowId: flow.flowId })}
                              onKeyDown={event => {
                                if (event.target === event.currentTarget && (event.key === "Enter" || event.key === " ")) {
                                  event.preventDefault();
                                  setView({ tab: "traffic", flowId: flow.flowId });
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
                              <td className="mock-cell-number">{byteText(flow.sizeBytes)}</td>
                              <td className="mock-row-actions">
                                <button
                                  type="button"
                                  className="mock-mock-this"
                                  disabled={Boolean(disabledReason)}
                                  title={disabledReason || (flow.runCell ? "从归档响应创建工作区规则" : undefined)}
                                  onClick={event => {
                                    event.stopPropagation();
                                    void mockFlow(flow);
                                  }}
                                >
                                  {mockingFlowId === flow.flowId ? "创建中..." : "Mock 这个"}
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
                            : currentOwnerCount
                              ? "等待请求"
                              : "尚未开始抓包"}
                        </strong>
                        <span>
                          {activeQuery
                            ? "搜索会同时匹配 URL 和请求、响应正文。"
                            : currentOwnerCount
                              ? "设备上的请求会自动出现在这里,不需要手动刷新。"
                              : externalOwnerCount
                                ? "其他工作区正在占用部分设备；选择空闲设备为当前工作区开始抓包。"
                                : `在设备范围里选择空闲设备,点「开始」为「${workspaceName}」抓包。`}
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
                        stale={Boolean(libraryError)}
                        appName={workspaceName}
                        query={ruleQuery}
                        onlyEnabled={onlyEnabled}
                        onQuery={setRuleQuery}
                        onOnlyEnabled={setOnlyEnabled}
                        onActivate={name => void editScene(() => activateScene(name))}
                        onNew={() =>
                          setDialog({
                            kind: "scene-new",
                            value: `场景 ${(library.scenes.length || 0) + 1}`,
                            appName: workspaceName,
                          })
                        }
                        onDelete={name =>
                          setDialog({
                            kind: "scene-delete",
                            value: name,
                            appName: workspaceName,
                          })
                        }
                        onTogglePaused={() => void editScene(pauseOrResumeAll)}
                      />
                      <div className="mock-rule-list-scroll">
                        <MockRuleList
                          library={library}
                          stale={Boolean(libraryError)}
                          query={ruleQuery}
                          onlyEnabled={onlyEnabled}
                          selectedRuleId={selectedRuleId ?? ""}
                          onSelect={ruleId => {
                            if (ruleId === selectedRuleId) return;
                            const select = () => setView({ tab: "rules", ruleId });
                            if (finishRuleEdit.current) finishRuleEdit.current(select);
                            else select();
                          }}
                          onToggleRule={toggleRule}
                          onResponse={(rule, responseId) => void editScene(() => selectResponse(rule, responseId))}
                          onStar={rule => withSavedRule(rule, starRule)}
                          onAction={(rule, action) => withSavedRule(rule, saved => handleRuleAction(saved, action))}
                        />
                      </div>
                    </>
                  ) : (
                    <div className="mock-flow-empty">
                      <FileJson size={28} strokeWidth={1.5} />
                      <strong>{libraryError ? "Mock 规则读取失败" : "正在读取 Mock 规则"}</strong>
                      <span>{libraryError || "规则来自当前工作区的 mocks/ 目录。"}</span>
                    </div>
                  )}
                </>
              )}
            </section>

            <aside
              className={"mock-right" + (detailOpen ? " is-open" : "")}
              style={{ width: detailOpen ? detailPanel.width : 0 }}
              aria-label="详情与规则编辑"
              aria-hidden={!detailOpen}
            >
              {detailOpen && (
                <ResizeHandle handleProps={detailPanel.handleProps} dragging={detailPanel.dragging} />
              )}
              {selectedFlow && !selectedRule && (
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
                  ref={finishRuleEdit}
                  key={selectedRule.ruleId}
                  rule={selectedRule}
                  saveRule={saveRule}
                  online={online}
                  refreshLibrary={refreshLibrary}
                  onClose={() => setView(current => ({ ...current, ruleId: undefined }))}
                />
              ) : selectedFlow ? (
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
                    {selectedFlow.runCell && (
                      <button
                        type="button"
                        className="mock-text-button"
                        onClick={() =>
                          navigate("runs", { workspaceId: workspace, ...selectedFlow.runCell })
                        }
                      >
                        查看来源运行
                      </button>
                    )}
                    {!workspaceInfo?.agentDisabled && (
                      <Button
                        size="sm"
                        variant="secondary"
                        icon={<MessageCircleQuestion size={16} strokeWidth={1.75} />}
                        onClick={() => askVilox(selectedFlow)}
                      >
                        问 Vilox
                      </Button>
                    )}
                    <PluginActions
                      placement="network.flow"
                      context={{
                        method: selectedFlow.method,
                        host: flowLocation(selectedFlow.url).host,
                        statusCode: selectedFlow.status,
                      }}
                    />
                  </div>
                  <FlowInspector
                    key={`${selectedFlow.flowId}:${selectedFlow.lifecycle ?? "closed"}`}
                    summary={selectedFlow}
                    workspace={workspace}
                    online={online}
                    runCell={selectedFlow.runCell}
                    library={library ?? undefined}
                    mockingFlowId={mockingFlowId}
                    onMock={() => void mockFlow(selectedFlow)}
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
        closeDisabledReason={dialogBusy ? "正在提交" : undefined}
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
              onClick={() => void editScene(submitDialog)}
            >
              {dialogBusy ? "处理中..." : dialogDestructive ? "删除" : "保存"}
            </Button>
          </>
        }
      >
        {dialog?.kind === "rule-delete" ? (
          <p>删除工作区「{dialog.appName}」的规则“{dialog.rule.name || dialog.rule.match.path}”及它的全部响应?此操作会立即生效。</p>
        ) : dialog?.kind === "scene-delete" ? (
          <p>删除工作区「{dialog.appName}」的场景“{dialog.value}”?当前规则和响应不会被删除。</p>
        ) : (
          <label className="mock-dialog-field">
            <span>{dialog?.kind === "scene-new" ? "场景名称" : "规则名称"}</span>
            <input
              autoFocus
              value={dialog && "value" in dialog ? dialog.value : ""}
              onChange={event =>
                dialog &&
                "value" in dialog &&
                setDialog({ ...dialog, value: event.target.value })
              }
              onKeyDown={event => {
                if (event.key === "Enter") void editScene(submitDialog);
              }}
            />
          </label>
        )}
      </Dialog>
    </>
  );
}

export function Network() {
  const {
    workspace,
    workspaceInfo,
    workspaces,
    devices,
    online,
    route,
    subscribeEngineEvents,
    reconnect,
    navigate,
  } = useStudio();
  const restore = flowRestoreFromHash(window.location.hash);
  return (
    <CapturePage
      key={workspace}
      workspace={workspace}
      workspaceInfo={workspaceInfo}
      workspaces={workspaces}
      devices={devices}
      deviceId={route.deviceId}
      restoreFlowId={restore.flowId}
      restoreArchive={restore.archive}
      online={online}
      reconnect={reconnect}
      navigate={navigate}
      subscribeEngineEvents={subscribeEngineEvents}
    />
  );
}
