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
import type { MockRule } from "../generated/protocol";
import type { DeviceView, WorkspaceView } from "../studio-state";
import { deviceName } from "../device-display";
import { useStudio } from "../StudioContext";
import { Button, Dialog, EmptyState, Menu, PageHeader, Skeleton, StatusDot, Tabs, toast } from "../ui";
import { ResizeHandle, usePanelResize } from "../resizable";
import { durationText, flowLocation, flowMockLabel, isMockableFlow, methodClass } from "../network-inspection";
import { fileName } from "../report-download";
import { DeviceScopePicker } from "./capture/DeviceScopePicker";
import { askViloxPayload, flowRestoreFromHash } from "./capture/askVilox";
import {
  captureApplications,
  captureErrorMessage,
  clearErrorMessage,
  conflictWorkspaceId,
  displayWorkspaceIds,
  workspaceLabels,
  type CaptureOwner,
} from "./capture/session";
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
  const [mainTab, setMainTab] = useState<MainTab>("traffic");
  const [selectedApplicationId, setSelectedApplicationId] = useState("");
  const [library, setLibrary] = useState<MockList | null>(null);
  const [libraryError, setLibraryError] = useState("");
  const [selectedRuleId, setSelectedRuleId] = useState("");
  const [selectedFlowId, setSelectedFlowId] = useState("");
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
  const [fileChanged, setFileChanged] = useState(false);
  const [editorEpoch, setEditorEpoch] = useState(0);
  const [dialog, setDialog] = useState<DialogState | null>(null);
  const [dialogBusy, setDialogBusy] = useState(false);
  const [captureOwners, setCaptureOwners] = useState<Record<string, CaptureOwner>>({});
  const [externalOwners, setExternalOwners] = useState<Record<string, CaptureOwner>>({});
  const [conflictOwners, setConflictOwners] = useState<Record<string, CaptureOwner>>({});
  const [captureErrors, setCaptureErrors] = useState<Record<string, string>>({});
  const [lease, setLease] = useState("");
  const [captureBusy, setCaptureBusy] = useState("");
  const [ca, setCA] = useState<CaptureCA | null>(null);
  const [caBusy, setCABusy] = useState(false);
  const [clearingFlows, setClearingFlows] = useState(false);
  const [includeArchive, setIncludeArchive] = useState(Boolean(restoreArchive));
  const flowEpoch = useRef(0);
  const libraryEpoch = useRef(0);
  const restoredFlow = useRef("");
  const stream = useRef<{ stream: EventSource; sessionId: string } | null>(null);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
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
  const applications = useMemo(() => captureApplications(workspaceInfo), [workspaceInfo]);
  const targetApplication = applications.find(app => app.id === selectedApplicationId) ?? applications[0];
  const targetAppName = targetApplication?.label
    || workspaceInfo?.name?.trim()
    || "当前应用";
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

  const inferredOwners = useMemo(() => {
    const result: Record<string, CaptureOwner> = {};
    for (const flow of flows) {
      if (flow.lifecycle !== "open" || !flow.deviceId) continue;
      if (result[flow.deviceId]) continue;
      result[flow.deviceId] = {
        deviceId: flow.deviceId,
        workspaceId: workspace,
        sessionId: "",
        proxy: devicesByID.get(flow.deviceId)?.proxy?.address ?? "",
        appName: targetAppName,
        source: "flows",
      };
    }
    return result;
  }, [devicesByID, flows, targetAppName, workspace]);

  const localOwners = useMemo(() => {
    const result: Record<string, CaptureOwner> = {};
    for (const [id, owner] of Object.entries(captureOwners)) {
      if (owner.workspaceId !== workspace || owner.sessionId !== lease) continue;
      result[id] = { ...owner, appName: targetAppName };
    }
    return result;
  }, [captureOwners, lease, targetAppName, workspace]);

  const owners = useMemo<Record<string, CaptureOwner>>(() => {
    const external: Record<string, CaptureOwner> = {};
    for (const [id, owner] of Object.entries(externalOwners)) {
      external[id] = {
        ...owner,
        proxy: owner.proxy || devicesByID.get(id)?.proxy?.address || "",
      };
    }
    return {
      ...inferredOwners,
      ...external,
      ...conflictOwners,
      ...localOwners,
    };
  }, [conflictOwners, devicesByID, externalOwners, inferredOwners, localOwners]);

  const localActiveDeviceIds = Object.keys(localOwners);
  const startableRows = onlineRows.filter(row => !owners[row.key]);
  const captureLease = Boolean(lease);
  const currentOwnerCount = new Set(
    Object.values(owners)
      .filter(owner => owner.workspaceId === workspace)
      .map(owner => owner.deviceId),
  ).size;
  const externalOwnerCount = Object.values(owners)
    .filter(owner => owner.workspaceId !== workspace)
    .length;
  const restoreTarget =
    clearScope &&
    clearScope.online &&
    clearDevice &&
    !owners[filter] &&
    (clearDevice.platform === "android" || clearDevice.kind === "physical")
      ? filter
      : "";

  function closeStream(current: EventSource) {
    current.onopen = null;
    current.onerror = null;
    current.close();
  }

  useEffect(() => {
    if (!workspace || !online) {
      setLease("");
      setCaptureOwners(current => (Object.keys(current).length ? {} : current));
      return;
    }
    const sessionId = crypto.randomUUID();
    const current = new EventSource(
      "/__vilox/events?workspace=" + encodeURIComponent(workspace) + "&captureSession=" + encodeURIComponent(sessionId),
    );
    stream.current = { stream: current, sessionId };
    setLease("");
    setCaptureOwners(currentOwners => (Object.keys(currentOwners).length ? {} : currentOwners));
    setCaptureErrors(currentErrors => (Object.keys(currentErrors).length ? {} : currentErrors));
    current.onopen = () => {
      if (stream.current?.stream !== current) return;
      setLease(sessionId);
    };
    current.onerror = () => {
      if (stream.current?.stream !== current) return;
      closeStream(current);
      stream.current = null;
      setLease("");
      setCaptureOwners(currentOwners => (Object.keys(currentOwners).length ? {} : currentOwners));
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
    setSelectedFlowId("");
    setSelectedRuleId("");
  }

  useEffect(() => {
    if (!selectedFlow || selectedRule || dialog) return;
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest(".mock-field-editor")) return;
      if (target?.closest(".code-editor-search")) return;
      closeDetail();
    }
    document.addEventListener("keydown", closeOnEscape);
    return () => document.removeEventListener("keydown", closeOnEscape);
  }, [dialog, selectedFlow, selectedRule]);

  useEffect(() => {
    if (!workspace || !online) {
      libraryEpoch.current += 1;
      setLibrary(null);
      setLibraryError("");
      return;
    }
    const request = ++libraryEpoch.current;
    let active = true;
    setLibraryError("");
    void mockList(workspace)
      .then(value => {
        if (active && request === libraryEpoch.current) setLibrary(value);
      })
      .catch(reason => {
        if (active && request === libraryEpoch.current) {
          setLibraryError(displayWorkspaceIds(errorMessage(reason, "Mock 规则读取失败"), labelsRef.current));
        }
      });
    return () => {
      active = false;
    };
  }, [online, workspace]);

  async function refreshLibrary() {
    if (!workspace || !online) return null;
    const request = ++libraryEpoch.current;
    try {
      const value = await mockList(workspace);
      if (request !== libraryEpoch.current) return value;
      setLibrary(value);
      setLibraryError("");
      return value;
    } catch (reason) {
      if (request !== libraryEpoch.current) return null;
      const message = displayWorkspaceIds(errorMessage(reason, "Mock 规则读取失败"), labels);
      setLibraryError(message);
      toast(message, "err");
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
      try {
        const next = await captureFlows(workspace, activeQuery, includeArchive);
        if (cancelled || requestEpoch !== flowEpoch.current) return;
        setFlows(next.sort(flowOrder));
        setFlowsError("");
      } catch (reason) {
        if (!cancelled && requestEpoch === flowEpoch.current) {
          setFlowsError(displayWorkspaceIds(errorMessage(reason, "流量读取失败"), labelsRef.current));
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
      if (event.kind === "capture.flow" && (!event.workspaceId || event.workspaceId === workspace)) {
        schedule();
      }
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
    if (!workspace || !online) {
      setExternalOwners(current => (Object.keys(current).length ? {} : current));
      return;
    }
    const others = workspaces.filter(app => app.workspaceId && app.workspaceId !== workspace);
    if (!others.length) {
      setExternalOwners(current => (Object.keys(current).length ? {} : current));
      return;
    }
    let cancelled = false;
    const currentLabels = workspaceLabels(workspaces);
    void Promise.allSettled(
      others.map(async app => ({
        workspaceId: app.workspaceId,
        flows: await captureFlows(app.workspaceId, "", false),
      })),
    ).then(results => {
      if (cancelled) return;
      const next: Record<string, CaptureOwner> = {};
      results.forEach((result, index) => {
        if (result.status !== "fulfilled") return;
        const workspaceId = others[index].workspaceId;
        const ordered = result.value.flows
          .filter(flow => flow.lifecycle === "open" && flow.deviceId)
          .sort((left, right) =>
            (right.seq ?? 0) - (left.seq ?? 0) || right.at.localeCompare(left.at),
          );
        for (const flow of ordered) {
          const id = flow.deviceId!;
          if (next[id]) continue;
          next[id] = {
            deviceId: id,
            workspaceId,
            sessionId: "",
            proxy: "",
            appName: currentLabels.get(workspaceId) ?? "其他应用",
            source: "flows",
          };
        }
      });
      setExternalOwners(next);
    });
    return () => {
      cancelled = true;
    };
  }, [flowRevision, online, workspace, workspaces]);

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
    setSelectedFlowId("");
    setSelectedRuleId("");
  }, [deviceFilter]);

  useEffect(() => {
    setFileChanged(false);
  }, [selectedRuleId, workspace]);

  useEffect(() => {
    if (!restoreFlowId || restoredFlow.current === restoreFlowId || flowsLoading || !flows.length) return;
    const match = visibleFlows.find(flow => flow.flowId === restoreFlowId);
    if (!match) return;
    restoredFlow.current = restoreFlowId;
    setSelectedRuleId("");
    setSelectedFlowId(match.flowId);
  }, [flows.length, flowsLoading, restoreFlowId, visibleFlows]);

  function messageOf(reason: unknown, fallback: string) {
    return displayWorkspaceIds(errorMessage(reason, fallback), labels);
  }

  async function startDevices(deviceIds: string[]) {
    if (!workspace || !online || !targetApplication || !lease || !deviceIds.length) return;
    const sessionId = lease;
    const targetName = targetAppName;
    const blocked: Record<string, string> = {};
    const eligible = deviceIds.filter(id => {
      const owner = owners[id];
      if (!owner || owner.source === "conflict") return true;
      blocked[id] = owner.workspaceId !== workspace
        ? `设备由「${owner.appName}」占用，请切换到对应工作区停止抓包`
        : "这台设备正由当前应用的其他会话或运行占用";
      return false;
    });
    if (Object.keys(blocked).length) {
      setCaptureErrors(current => ({ ...current, ...blocked }));
    }
    if (!eligible.length) {
      if (Object.keys(blocked).length) {
        toast("设备正在由其他应用或会话抓包，未启动抓包", "err");
      }
      return;
    }
    setCaptureBusy(eligible.slice().sort().join("\n"));
    try {
      await (pendingCapture = pendingCapture.then(async () => {
        setCaptureErrors(current => {
          const next = { ...current };
          for (const id of eligible) delete next[id];
          return next;
        });
        const results = await Promise.allSettled(
          eligible.map(id => captureStart(workspace, id, sessionId)),
        );
        const started: Record<string, CaptureOwner> = {};
        const conflicts: Record<string, CaptureOwner> = {};
        const errors: Record<string, string> = {};
        results.forEach((result, index) => {
          const id = eligible[index];
          if (result.status === "fulfilled") {
            started[id] = {
              deviceId: id,
              workspaceId: workspace,
              sessionId,
              proxy: result.value.proxy,
              appName: targetName,
              source: "studio",
            };
            return;
          }
          errors[id] = captureErrorMessage(
            result.reason,
            devicesByID.get(id),
            workspaces,
            labels,
            "抓包启动失败",
            workspace,
          );
          const ownerId = conflictWorkspaceId(result.reason, workspaces);
          if (ownerId) {
            conflicts[id] = {
              deviceId: id,
              workspaceId: ownerId,
              sessionId: "",
              proxy: "",
              appName: ownerId === workspace ? targetName : labels.get(ownerId) ?? "其他应用",
              source: "conflict",
            };
          }
        });
        if (Object.keys(started).length) {
          setCaptureOwners(current => ({ ...current, ...started }));
        }
        setConflictOwners(current => {
          const next = { ...current };
          for (const id of eligible) delete next[id];
          return { ...next, ...conflicts };
        });
        setCaptureErrors(current => {
          const next = { ...current, ...errors };
          for (const id of Object.keys(started)) delete next[id];
          return next;
        });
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
      if (localOwners[id]) {
        targets.push(id);
        continue;
      }
      const owner = owners[id];
      if (owner) {
        failures.push(`${deviceName(devicesByID.get(id))} · 由「${owner.appName}」占用，本页不能停止`);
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
        await Promise.all(targets.map(async id => {
          try {
            await captureStop(workspace, id, sessionId);
            setCaptureErrors(current => {
              if (!(id in current)) return current;
              const next = { ...current };
              delete next[id];
              return next;
            });
            setCaptureOwners(current => {
              if (current[id]?.sessionId !== sessionId) return current;
              const next = { ...current };
              delete next[id];
              return next;
            });
          } catch (reason) {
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
      await captureClear(workspace, targetDevice);
      flowEpoch.current += 1;
      setFlows(current => current.filter(flow =>
        flow.runCell || Boolean(targetDevice && flow.deviceId !== targetDevice),
      ));
      setSelectedFlowId("");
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

  async function activateScene(name: string) {
    if (!workspace || !library || name === scene?.name) return;
    try {
      await mockScene(workspace, "activate", name);
      await refreshLibrary();
      toast("已切换场景", "ok");
    } catch (reason) {
      toast(messageOf(reason, "切换场景失败"), "err");
    }
  }

  async function pauseOrResumeAll() {
    if (!workspace || !library || !scene) return;
    const enabled = Object.values(scene.selections).some(value => typeof value === "string");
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
      toast(messageOf(reason, "切换规则失败"), "err");
    }
  }

  async function toggleRule(rule: MockRule, enabled: boolean) {
    if (!workspace || !library) return;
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
      toast(messageOf(reason, "切换规则失败"), "err");
    }
  }

  async function selectResponse(rule: MockRule, responseId: string | null) {
    if (!workspace) return;
    try {
      await mockSelect(workspace, rule.ruleId, responseId);
      await refreshLibrary();
    } catch (reason) {
      toast(messageOf(reason, "选择响应失败"), "err");
    }
  }

  async function starRule(rule: MockRule) {
    if (!workspace) return;
    try {
      await mockSave(workspace, { ...rule, starred: !rule.starred }, rule.hash ?? "");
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
      const result = await mockSave(
        workspace,
        {
          ...rule,
          responses: [...rule.responses, { ...response, responseId: "", name: `${response.name} 副本` }],
        },
        rule.hash ?? "",
      );
      const added = result.rule.responses.find(item => !before.has(item.responseId));
      if (added) await mockSelect(workspace, rule.ruleId, added.responseId);
      await refreshLibrary();
      toast("已复制为新响应", "ok");
    } catch (reason) {
      toast(messageOf(reason, "复制响应失败"), "err");
    }
  }

  function handleRuleAction(rule: MockRule, action: RuleAction) {
    if (action === "duplicate") void duplicateResponse(rule);
    else if (action === "delete") {
      setDialog({ kind: "rule-delete", rule, appName: targetAppName });
    } else {
      setDialog({ kind: "rule-rename", value: rule.name ?? "", rule, appName: targetAppName });
    }
  }

  async function submitDialog() {
    if (!workspace || !dialog || dialogBusy) return;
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
      toast(messageOf(reason, "操作失败"), "err");
    } finally {
      setDialogBusy(false);
    }
  }

  async function mockFlow(flow: CaptureFlowSummary) {
    if (!workspace || !online || mockingFlowId || !isMockableFlow(flow)) return;
    setMockingFlowId(flow.flowId);
    try {
      const result = await mockFromFlow(workspace, flow.flowId, { runCell: flow.runCell });
      await refreshLibrary();
      setSelectedRuleId(result.rule.ruleId);
      setSelectedFlowId(flow.flowId);
      setMainTab("rules");
      toast("已创建 Mock 响应,可直接修改", "ok");
    } catch (reason) {
      toast(messageOf(reason, "Mock 这个失败"), "err");
    } finally {
      setMockingFlowId("");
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
    navigate("overview", { workspaceId: workspace });
  }

  async function patchField(pointer: string, value: unknown) {
    if (!workspace || !selectedFlow) throw new Error("请先选择一条请求");
    const result = await mockFromFlow(workspace, selectedFlow.flowId, {
      patch: { fieldPath: pointer, value },
      runCell: selectedFlow.runCell,
    });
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
    setEditorEpoch(value => value + 1);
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
                    setMainTab(next);
                    if (next === "rules") setSelectedFlowId("");
                    else setSelectedRuleId("");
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
                <label
                  className="mock-env"
                  title="手动抓包、网络环境和 Mock 场景使用的当前工作区应用"
                  style={{ display: "inline-flex", alignItems: "center", gap: 6, color: "var(--text-muted)", fontSize: 11 }}
                >
                  <span>目标应用</span>
                  <select
                    aria-label="目标应用"
                    value={targetApplication?.id ?? ""}
                    disabled={!applications.length}
                    onChange={event => setSelectedApplicationId(event.target.value)}
                  >
                    {!applications.length && <option value="">未配置应用</option>}
                    {applications.map(app => (
                      <option key={app.id} value={app.id}>
                        {app.label}
                      </option>
                    ))}
                  </select>
                </label>
                {startableRows.length > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    title={`为「${targetAppName}」在空闲设备上开始抓包`}
                    disabled={!onlineRows.length || Boolean(captureBusy) || !captureLease || !targetApplication}
                    onClick={() => void startDevices(startableRows.map(row => row.key))}
                  >
                    全部开始抓包
                  </Button>
                )}
                {localActiveDeviceIds.length > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    title="停止本页启动的全部抓包，不影响其他工作区"
                    disabled={Boolean(captureBusy)}
                    onClick={() => void stopDevices(localActiveDeviceIds)}
                  >
                    全部停止
                  </Button>
                )}
                {libraryError && <span className="mock-inline-error">{libraryError}</span>}
                <EnvironmentTag workspace={workspace} appName={targetAppName} online={online} />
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
                      captureReady={captureLease && Boolean(targetApplication)}
                      targetAppName={targetAppName}
                      onSelect={setDeviceFilter}
                      onStart={deviceIds => void startDevices(deviceIds)}
                      onStop={deviceIds => void stopDevices(deviceIds)}
                    />
                    {restoreTarget && (
                      <button
                        type="button"
                        className="mock-text-button"
                        title={`按「${targetAppName}」检查并恢复当前网络上由 Vilox 设置的代理`}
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
                        ? `清空 ${deviceName(clearDevice)} 在当前应用中的实时流量；运行归档保留`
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
                          <th aria-label="操作" />
                        </tr>
                      </thead>
                      <tbody>
                        {visibleFlows.map(flow => {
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
                              onKeyDown={event => {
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
                                  disabled={!online || mockingFlowId === flow.flowId || !isMockableFlow(flow)}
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
                                ? "其他工作区正在占用部分设备；选择空闲设备为当前应用开始抓包。"
                                : `在设备范围里选择空闲设备,点「开始」为「${targetAppName}」抓包。`}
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
                        appName={targetAppName}
                        query={ruleQuery}
                        onlyEnabled={onlyEnabled}
                        onQuery={setRuleQuery}
                        onOnlyEnabled={setOnlyEnabled}
                        onActivate={name => void activateScene(name)}
                        onNew={() =>
                          setDialog({
                            kind: "scene-new",
                            value: `场景 ${(library.scenes.length || 0) + 1}`,
                            appName: targetAppName,
                          })
                        }
                        onDelete={name =>
                          setDialog({
                            kind: "scene-delete",
                            value: name,
                            appName: targetAppName,
                          })
                        }
                        onPauseAll={() => void pauseOrResumeAll()}
                        onResumeAll={() => void pauseOrResumeAll()}
                      />
                      <div className="mock-rule-list-scroll">
                        <MockRuleList
                          library={library}
                          query={ruleQuery}
                          onlyEnabled={onlyEnabled}
                          selectedRuleId={selectedRuleId}
                          onSelect={ruleId => {
                            setSelectedRuleId(ruleId);
                            setSelectedFlowId("");
                          }}
                          onToggleRule={(rule, enabled) => void toggleRule(rule, enabled)}
                          onResponse={(rule, responseId) => void selectResponse(rule, responseId)}
                          onStar={rule => void starRule(rule)}
                          onAction={handleRuleAction}
                        />
                      </div>
                    </>
                  ) : (
                    <div className="mock-flow-empty">
                      <FileJson size={28} strokeWidth={1.5} />
                      <strong>{libraryError ? "Mock 规则读取失败" : "正在读取 Mock 规则"}</strong>
                      <span>{libraryError || "规则来自当前应用的 mocks/ 目录。"}</span>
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
                          navigate("runs", {
                            workspaceId: workspace,
                            runId: selectedFlow.runCell!.runId,
                          })
                        }
                      >
                        查看来源运行
                      </button>
                    )}
                    <Button
                      size="sm"
                      variant="secondary"
                      icon={<MessageCircleQuestion size={16} strokeWidth={1.75} />}
                      onClick={() => askVilox(selectedFlow)}
                    >
                      问 Vilox
                    </Button>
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
                    mocking={mockingFlowId === selectedFlow.flowId}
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
          <p>删除「{dialog.appName}」的规则“{dialog.rule.name || dialog.rule.match.path}”及它的全部响应?此操作会立即生效。</p>
        ) : dialog?.kind === "scene-delete" ? (
          <p>删除「{dialog.appName}」的场景“{dialog.value}”?当前规则和响应不会被删除。</p>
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
