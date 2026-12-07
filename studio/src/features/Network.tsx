import { useEffect, useState } from "react";
import {
  ChevronDown,
  CircleCheck,
  Copy,
  Eraser,
  FileJson,
  RadioTower,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import type { CaptureFlowEvent, MockRule } from "../generated/protocol";
import type { DeviceView } from "../studio-state";
import { useStudio } from "../StudioContext";
import { Button, Dialog, EmptyState, Menu, PageHeader, Skeleton, StatusDot, Tabs, toast } from "../ui";
import { ResizeHandle, usePanelResize } from "../resizable";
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
  reconnect,
  subscribeEngineEvents,
}: {
  workspace: string;
  devices: DeviceView[];
  deviceId?: string;
  online: boolean;
  reconnect: () => void;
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
  const [ca, setCA] = useState<CaptureCA | null>(null);
  const [caBusy, setCABusy] = useState(false);
  const [caError, setCAError] = useState("");
  const [clearedAt, setClearedAt] = useState(0);
  const detailPanel = usePanelResize({
    storageKey: "vilox:panel:network:right",
    defaultWidth: 440,
    min: 340,
    max: 640,
    side: "right",
  });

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
  // 清空:引擎暂时没有 capture.clear,前端以清空时刻的 flowId/at 为界隐藏之前的行。
  // 新到的流(merge 进来 at 更新)不受清空影响。
  const visibleFlows = clearedAt
    ? flows.filter((flow) => Date.parse(flow.at) >= clearedAt)
    : flows;
  const selectedRow = rows.find((row) => row.key === deviceFilter) ?? null;
  const activeCount = Object.keys(captureSession).length;
  const caFile = ca?.file ?? "";
  const detailOpen = Boolean(selectedRule || summary);
  const caDeviceId =
    deviceFilter && deviceFilter !== "__local__" ? deviceFilter : Object.keys(captureSession)[0] ?? "";

  // 进入抓包页就默认对全部在线设备开抓:用户视角"抓包"就是这个页面的常态,
  // 逐设备手动开始是多余的一步。筛选用下拉,不再占用一条边栏。
  useEffect(() => {
    if (!workspace || !online) return;
    const pending = rows.filter(
      (row) => row.online && row.deviceId && !captureSession[row.deviceId],
    );
    if (!pending.length) return;
    let cancelled = false;
    for (const row of pending) {
      void captureStart(workspace, row.deviceId)
        .then((value) => {
          if (cancelled) return;
          setCaptureSession((current) =>
            current[row.deviceId] ? current : { ...current, [row.deviceId]: value.proxy },
          );
        })
        .catch(() => undefined);
    }
    return () => {
      cancelled = true;
    };
  }, [workspace, online, devices]);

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
      setSelectedFlowId(flow.flowId);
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
                <span className="mock-capture-state">
                  <StatusDot
                    tone={activeCount ? "info" : "muted"}
                    label={activeCount ? `${activeCount} 台抓包中` : "等待设备"}
                  />
                </span>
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
                      label: caBusy ? "证书读取中..." : caFile ? `${fileName(caFile)} · ${ca?.installed ? "已安装" : "未安装"}` : "查看 CA 证书",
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
                    <label className="mock-device-filter">
                      <span className="mock-device-filter-label">设备</span>
                      <select
                        value={deviceFilter}
                        aria-label="按设备筛选流量"
                        onChange={(event) => setDeviceFilter(event.target.value)}
                      >
                        <option value="">全部设备</option>
                        {rows.map((row) => (
                          <option key={row.key} value={row.key}>
                            {row.name}{row.online ? "" : "(离线)"}
                          </option>
                        ))}
                      </select>
                      <ChevronDown size={13} strokeWidth={1.75} className="mock-device-filter-caret" />
                    </label>
                    {selectedRow && captureSession[selectedRow.deviceId] ? (
                      <button
                        type="button"
                        className="mock-proxy-chip"
                        title="复制代理地址"
                        onClick={() => copyText(captureSession[selectedRow.deviceId], "已复制代理地址")}
                      >
                        {captureSession[selectedRow.deviceId]}
                      </button>
                    ) : null}
                    <span className="mock-toolbar-spacer" />
                    <button
                      type="button"
                      className="mock-text-button"
                      title="清空当前流量列表"
                      aria-label="清空流量"
                      disabled={!visibleFlows.length && !flows.length}
                      onClick={() => {
                        setClearedAt(Date.now());
                        setSelectedFlowId("");
                      }}
                    >
                      <Eraser size={14} strokeWidth={1.75} />
                      <span>清空</span>
                    </button>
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
                        {visibleFlows.map((flow) => {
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
                              : "等待设备接入"}
                        </strong>
                        <span>
                          {activeQuery
                            ? "搜索会同时匹配 URL 和请求、响应正文。"
                            : activeCount
                              ? "设备上的请求会自动出现在这里,不需要手动刷新。"
                              : "设备接入后自动开始抓包,不需要手动操作。"}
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
              <div className="mock-detail-scrim" onClick={() => {
                setSelectedFlowId("");
                setSelectedRuleId("");
              }} />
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
                  onClick={() => {
                    setSelectedFlowId("");
                    setSelectedRuleId("");
                  }}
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
  const { workspace, devices, online, route, subscribeEngineEvents, reconnect } = useStudio();
  return (
    <CapturePage
      workspace={workspace}
      devices={devices}
      deviceId={route.deviceId}
      online={online}
      reconnect={reconnect}
      subscribeEngineEvents={subscribeEngineEvents}
    />
  );
}
