import { useEffect, useState } from "react";
import {
  Copy,
  FileJson,
  FolderOpen,
  Play,
  RadioTower,
  RefreshCw,
  Search,
  Square,
  X,
} from "lucide-react";
import type { CaptureFlowEvent, MockRule } from "../generated/protocol";
import type { DeviceView } from "../studio-state";
import { useStudio } from "../StudioContext";
import { Button, Dialog, EmptyState, StatusDot, Tabs, toast } from "../ui";
import { durationText, flowLocation, flowMockLabel, methodClass } from "../network-inspection";
import { fileName } from "../report-download";
import { EnvironmentTag } from "./mock/EnvironmentTag";
import { FlowInspector } from "./mock/FlowInspector";
import { MockRuleEditor } from "./mock/MockRuleEditor";
import { MockRuleList, MockSceneBar, type RuleAction } from "./mock/MockRuleList";
import { activeScene, ruleForFlow, selectedResponseId } from "./mock/model";
import {
  captureCA,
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

interface CaptureRow {
  key: string;
  deviceId: string;
  name: string;
  online: boolean;
  platform: DeviceView["platform"];
  kind: string;
  proxy?: DeviceView["proxy"];
}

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

function nativeStudio() {
  return "__TAURI_INTERNALS__" in window;
}

function flowOrder(left: CaptureFlowSummary, right: CaptureFlowSummary) {
  if (left.seq !== undefined && right.seq !== undefined) return right.seq - left.seq;
  return right.at.localeCompare(left.at);
}

function captureSummary(value: CaptureFlowEvent): CaptureFlowSummary {
  return {
    ...value,
    method: value.method ?? value.methodPreview,
    url: value.url ?? value.urlPreview,
    ...(value.ruleId ?? (value.ruleIdTruncated ? undefined : value.ruleIdPreview)
      ? { ruleId: value.ruleId ?? value.ruleIdPreview }
      : {}),
  };
}

function mergeFlows(current: CaptureFlowSummary[], next: CaptureFlowSummary[]) {
  const merged = new Map<string, CaptureFlowSummary>();
  for (const flow of current) merged.set(flow.flowId, flow);
  for (const flow of next) {
    merged.set(flow.flowId, { ...merged.get(flow.flowId), ...flow });
  }
  return [...merged.values()].sort(flowOrder);
}

export default function CapturePage({
  workspace,
  devices,
  deviceId,
  online,
  subscribeEngineEvents,
}: {
  workspace: string;
  devices: DeviceView[];
  deviceId?: string;
  online: boolean;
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
  const [captureBusy, setCaptureBusy] = useState("");
  const [ca, setCA] = useState<CaptureCA | null>(null);
  const [caBusy, setCABusy] = useState(false);
  const [caError, setCAError] = useState("");

  const rows: CaptureRow[] = devices.map((device) => ({
    key: device.deviceId,
    deviceId: device.deviceId,
    name: device.name || device.deviceId,
    online: device.connection !== "offline",
    platform: device.platform,
    kind: device.kind,
    proxy: device.proxy,
  }));
  const scene = library ? activeScene(library) : null;
  const selectedRule = library?.rules.find((rule) => rule.ruleId === selectedRuleId) ?? null;
  const summary = flows.find((flow) => flow.flowId === selectedFlowId) ?? null;
  const selectedRow = rows.find((row) => row.key === deviceFilter) ?? null;
  const activeCount = Object.keys(captureSession).length;
  const caFile = ca?.file ?? "";
  const caDeviceId =
    deviceFilter && deviceFilter !== "__local__" ? deviceFilter : Object.keys(captureSession)[0] ?? "";

  useEffect(() => {
    const liveIds = new Set(rows.map((row) => row.deviceId));
    setCaptureSession((current) => {
      const entries = Object.entries(current).filter(([deviceId]) => liveIds.has(deviceId));
      return entries.length === Object.keys(current).length ? current : Object.fromEntries(entries);
    });
  }, [devices]);

  function loadLibrary() {
    return mockList(workspace).then((value) => {
      setLibrary(value);
      setLibraryError("");
      return value;
    });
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
      return;
    }
    let cancelled = false;
    const device = deviceFilter === "__local__" ? "" : deviceFilter;
    setFlowsLoading(true);
    async function load() {
      try {
        const next = await captureFlows(workspace, device, activeQuery);
        if (cancelled) return;
        setFlows(next);
        setFlowsError("");
      } catch (reason) {
        if (!cancelled) setFlowsError(reason instanceof Error ? reason.message : "流量读取失败");
      } finally {
        if (!cancelled) setFlowsLoading(false);
      }
    }
    void load();
    return () => {
      cancelled = true;
    };
  }, [workspace, online, deviceFilter, activeQuery, flowRevision]);

  useEffect(() => {
    if (!workspace || !online) return;
    const device = deviceFilter === "__local__" ? "" : deviceFilter;
    const unsubscribe = subscribeEngineEvents(event => {
      if (event.kind !== "capture.flow") return;
      const data = event.data as CaptureFlowEvent | undefined;
      if (!data?.flowId) return;
      const summary = captureSummary(data);
      if (device && summary.deviceId !== device) return;
      setFlows(current => mergeFlows(current, [summary]));
      setFlowsError("");
    });
    return () => {
      unsubscribe();
    };
  }, [workspace, online, deviceFilter, subscribeEngineEvents]);

  async function startCapture(row: CaptureRow) {
    if (!online || !row.deviceId || captureBusy) return;
    setCaptureBusy(row.key);
    try {
      const value = await captureStart(workspace, row.deviceId);
      setCaptureSession((current) => ({ ...current, [row.deviceId]: value.proxy }));
      setDeviceFilter(row.key);
      setMainTab("traffic");
      toast(`已开始抓包 · ${value.proxy}`, "ok");
      void loadCA(row.deviceId);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "开始抓包失败", "err");
    } finally {
      setCaptureBusy("");
    }
  }

  async function stopCapture(row: CaptureRow) {
    if (!row.deviceId || captureBusy) return;
    setCaptureBusy(row.key);
    try {
      await captureStop(workspace, row.deviceId);
      setCaptureSession((current) => {
        const next = { ...current };
        delete next[row.deviceId];
        return next;
      });
      toast("已停止抓包", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "停止抓包失败", "err");
    } finally {
      setCaptureBusy("");
    }
  }

  async function loadCA(targetDeviceId?: string) {
    if (!workspace || !online || caBusy) return;
    setCABusy(true);
    setCAError("");
    try {
      setCA(await captureCA(workspace, targetDeviceId || caDeviceId || undefined));
    } catch (reason) {
      setCAError(reason instanceof Error ? reason.message : "证书读取失败");
    } finally {
      setCABusy(false);
    }
  }

  async function revealCA() {
    if (!ca?.file) return;
    if (!nativeStudio()) {
      copyText(ca.file, "已复制证书路径");
      return;
    }
    try {
      const { invoke } = await import("@tauri-apps/api/core");
      await invoke("studio_reveal", { path: ca.file });
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "无法打开证书位置", "err");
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
    if (!workspace || mockingFlow || flow.lifecycle === "open") return;
    setMockingFlow(flow.flowId);
    try {
      const result = await mockFromFlow(workspace, flow.flowId);
      await refreshLibrary();
      setSelectedRuleId(result.rule.ruleId);
      setSelectedFlowId("");
      setMainTab("rules");
      toast("已创建 Mock 响应,可直接修改", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "Mock 这个失败", "err");
    } finally {
      setMockingFlow("");
    }
  }

  async function patchField(pointer: string, value: unknown) {
    if (!selectedFlowId) throw new Error("请先选择一条请求");
    const result = await mockFromFlow(workspace, selectedFlowId, { fieldPath: pointer, value });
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
        ) : (
          <div className="mock-capture-layout">
            <aside className="mock-rail" aria-label="抓包来源和证书">
              <header className="mock-rail-head">
                <div>
                  <RadioTower size={15} strokeWidth={1.75} />
                  <h1>抓包</h1>
                </div>
              </header>
              <div className="mock-rail-scroll">
                <div className="mock-rail-label">
                  来源 <span>{rows.length}</span>
                </div>
                {rows.map((row) => {
                  const proxy = captureSession[row.deviceId];
                  const active = Boolean(proxy);
                  return (
                    <div
                      className={
                        "mock-device-card" +
                        (active ? " is-active" : "") +
                        (deviceFilter === row.key ? " is-selected" : "")
                      }
                      key={row.key}
                      role="button"
                      tabIndex={0}
                      onClick={() => setDeviceFilter(deviceFilter === row.key ? "" : row.key)}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          setDeviceFilter(deviceFilter === row.key ? "" : row.key);
                        }
                      }}
                    >
                      <div className="mock-device-top">
                        <div>
                          <strong title={row.name}>{row.name}</strong>
                          <StatusDot
                            tone={active ? "info" : row.online ? "muted" : "warn"}
                            label={active ? "抓包中" : row.online ? "未抓包" : "离线"}
                          />
                        </div>
                        <Button
                          size="sm"
                          variant={active ? "ghost" : "secondary"}
                          disabled={!online || !row.online || captureBusy === row.key}
                          icon={
                            active ? (
                              <Square size={14} strokeWidth={1.75} />
                            ) : (
                              <Play size={14} strokeWidth={1.75} />
                            )
                          }
                          onClick={(event) => {
                            event.stopPropagation();
                            if (active) void stopCapture(row);
                            else void startCapture(row);
                          }}
                        >
                          {captureBusy === row.key ? "处理中..." : active ? "停止" : "开始"}
                        </Button>
                      </div>
                      {proxy ? (
                        <button
                          type="button"
                          className="mock-device-address"
                          title="复制代理地址"
                          onClick={(event) => {
                            event.stopPropagation();
                            copyText(proxy, "已复制代理地址");
                          }}
                        >
                          {proxy}
                        </button>
                      ) : row.proxy?.address && row.proxy.hint ? (
                        <button
                          type="button"
                          className="mock-device-address"
                          title={row.proxy.hint ? `${row.proxy.address} · ${row.proxy.hint}` : "复制代理地址"}
                          onClick={(event) => {
                            event.stopPropagation();
                            copyText(row.proxy!.address, "已复制代理地址");
                          }}
                        >
                          {row.proxy.address}
                        </button>
                      ) : (
                        <span className="mock-device-address is-idle">
                          {row.online ? "未抓包" : "设备离线"}
                        </span>
                      )}
                    </div>
                  );
                })}
                {!rows.length && <p className="mock-rail-empty">暂无在线设备</p>}

                <div className="mock-device-card" style={{ cursor: "default" }}>
                  <div className="mock-device-top">
                    <div>
                      <strong>Mac 本机</strong>
                      <StatusDot tone="muted" label="随 iOS 模拟器" />
                    </div>
                  </div>
                  <span className="mock-device-address">连接 iOS 模拟器后共用抓包端口</span>
                </div>

                <div className="mock-rail-label">场景</div>
                <p className="mock-rail-empty">{scene?.name ?? "读取中..."}</p>

                <div className="mock-rail-label">证书</div>
                <div className="mock-rail-tools">
                  <button
                    type="button"
                    className="mock-text-button"
                    disabled={!online || caBusy}
                    onClick={() => void loadCA()}
                  >
                    <FileJson size={14} strokeWidth={1.75} />
                    {caBusy ? "读取中..." : "查看 CA"}
                  </button>
                  {caFile && (
                    <button
                      type="button"
                      className="mock-icon-button"
                      title="复制证书路径"
                      aria-label="复制证书路径"
                      onClick={() => copyText(caFile, "已复制证书路径")}
                    >
                      <Copy size={14} strokeWidth={1.75} />
                    </button>
                  )}
                  {caFile && nativeStudio() && (
                    <button
                      type="button"
                      className="mock-icon-button"
                      title="在 Finder 显示"
                      aria-label="在 Finder 显示"
                      onClick={() => void revealCA()}
                    >
                      <FolderOpen size={14} strokeWidth={1.75} />
                    </button>
                  )}
                </div>
                {caFile && (
                  <p className="mock-rail-empty" title={caFile}>
                    {fileName(caFile)} · {ca?.installed ? "已安装" : "未检测到安装"}
                  </p>
                )}
                {caError && <p className="mock-rail-empty">{caError}</p>}
                <p className="mock-rail-empty">真机安装证书后,需要在系统设置中手动信任。</p>
              </div>
            </aside>

            <section className="mock-center" aria-label="流量与 Mock 规则">
              <div className="mock-topbar">
                <Tabs
                  items={[
                    { id: "traffic", label: "流量", count: flows.length },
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
                {libraryError && <span className="mock-inline-error">{libraryError}</span>}
                <EnvironmentTag workspace={workspace} online={online} />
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
                    <span className="mock-flow-status">
                      <StatusDot
                        tone={activeCount ? "info" : "muted"}
                        label={activeCount ? `${activeCount} 台抓包中` : "等待开始"}
                      />
                      {selectedRow && captureSession[selectedRow.deviceId] ? (
                        <button
                          type="button"
                          onClick={() => copyText(captureSession[selectedRow.deviceId], "已复制代理地址")}
                        >
                          {captureSession[selectedRow.deviceId]}
                        </button>
                      ) : null}
                    </span>
                    <button
                      type="button"
                      className="mock-icon-button"
                      title="刷新流量"
                      aria-label="刷新流量"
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
                          <th>Host</th>
                          <th>Path</th>
                          <th>耗时</th>
                          <th aria-label="操作" />
                        </tr>
                      </thead>
                      <tbody>
                        {flows.map((flow) => {
                          const location = flowLocation(flow.url);
                          const mockLabel = flowMockLabel(flow);
                          const rule = library ? ruleForFlow(library, flow) : null;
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
                              <td className="mock-cell-host" title={location.host}>
                                {location.host}
                              </td>
                              <td className="mock-cell-path" title={flow.error || location.path}>
                                <span>{location.path}</span>
                                {mockLabel && (
                                  <small>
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
                                  disabled={!online || mockingFlow === flow.flowId || flow.lifecycle === "open"}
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
                    {!flows.length && !flowsLoading && (
                      <div className="mock-flow-empty">
                        <div className="mock-empty-badge">
                          <FileJson size={20} strokeWidth={1.5} />
                        </div>
                        <strong>
                          {activeQuery
                            ? "没有匹配的流量"
                            : activeCount
                              ? "等待请求"
                              : "开始抓包后,请求会出现在这里"}
                        </strong>
                        <span>
                          {activeQuery
                            ? "搜索会同时匹配 URL 和请求、响应正文。"
                            : activeCount
                              ? "设备上的请求会自动刷新,不需要手动刷新。"
                              : "在左侧选择设备,点“开始”。"}
                        </span>
                      </div>
                    )}
                    {flowsLoading && !flows.length && (
                      <div className="mock-detail-skeleton">
                        <span />
                        <span />
                        <span />
                      </div>
                    )}
                  </div>
                  <footer className="mock-flow-foot">
                    <span>{flows.length ? `${flows.length} 条请求` : "0 条请求"}</span>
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

            <aside className="mock-right" aria-label="详情与规则编辑">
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
                <FlowInspector
                  key={`${summary.flowId}:${summary.lifecycle ?? "closed"}`}
                  summary={summary}
                  workspace={workspace}
                  online={online}
                  library={library}
                  mocking={mockingFlow === summary.flowId}
                  onMock={() => void mockFlow(summary)}
                  onPatchField={patchField}
                />
              ) : (
                <div className="mock-right-empty">
                  <div className="mock-empty-badge">
                    <FileJson size={20} strokeWidth={1.5} />
                  </div>
                  <strong>选择一条请求或规则</strong>
                  <span>请求详情、原始/Mock 响应对照和规则编辑会显示在这里。</span>
                  <div className="mock-empty-actions">
                    <button
                      type="button"
                      className="mock-text-button"
                      onClick={() => {
                        setMainTab("traffic");
                        setSelectedRuleId("");
                      }}
                    >
                      看流量
                    </button>
                    <button
                      type="button"
                      className="mock-text-button"
                      onClick={() => {
                        setMainTab("rules");
                        setSelectedFlowId("");
                      }}
                    >
                      看 Mock 规则
                    </button>
                  </div>
                </div>
              )}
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
  const { workspace, devices, online, route, subscribeEngineEvents } = useStudio();
  return (
    <CapturePage
      workspace={workspace}
      devices={devices}
      deviceId={route.deviceId}
      online={online}
      subscribeEngineEvents={subscribeEngineEvents}
    />
  );
}
