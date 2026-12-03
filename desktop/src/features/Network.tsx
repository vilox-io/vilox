import { useEffect, useRef, useState } from "react";
import {
  Copy,
  Download,
  FileJson,
  Globe2,
  Play,
  RadioTower,
  RefreshCw,
  Search,
  Square,
  X,
} from "lucide-react";
import { call } from "../bridge";
import { deviceLabel } from "../device-state";
import { useStudio } from "../StudioContext";
import type { Perform, Session } from "../types";
import type {
  Device,
  MockLibrary,
  MockLibraryWriteResult,
  MockRule,
  MockScene,
  NetworkFlowSummary,
} from "../generated/protocol";
import { Button, Dialog, EmptyState, StatusDot, Tabs, toast } from "../ui";
import { EnvironmentTag } from "./mock/EnvironmentTag";
import { FlowInspector } from "./mock/FlowInspector";
import { MockRuleEditor } from "./mock/MockRuleEditor";
import { MockRuleList, MockSceneBar, type RuleAction } from "./mock/MockRuleList";
import {
  activeScene,
  ruleForFlow,
  selectedResponseId,
  type FlowSummaryWithTiming,
} from "./mock/model";
import "../styles/network.css";

const macAddress = "127.0.0.1:9100";

function flowLocation(url: string) {
  try {
    const parsed = new URL(url);
    return { host: parsed.host || "—", path: `${parsed.pathname}${parsed.search}` || "/" };
  } catch {
    const match = url.match(/^[a-z]+:\/\/([^/]+)(.*)$/i);
    return match ? { host: match[1], path: match[2] || "/" } : { host: "—", path: url };
  }
}

function timing(flow: FlowSummaryWithTiming) {
  return flow.durationMs === undefined ? "—" : `${Math.round(flow.durationMs)} ms`;
}

function size(flow: FlowSummaryWithTiming) {
  if (flow.sizeBytes === undefined) return "—";
  const value = Number(flow.sizeBytes);
  if (!Number.isFinite(value)) return String(flow.sizeBytes);
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${(value / 1024 / 1024).toFixed(1)} MB`;
}

function mergeFlowPages(pages: FlowSummaryWithTiming[][]) {
  const flows = new Map<string, FlowSummaryWithTiming>();
  for (const page of pages) {
    for (const flow of page) flows.set(flow.flowId, flow);
  }
  return [...flows.values()].sort((left, right) => right.at.localeCompare(left.at));
}

function methodClass(method: string) {
  switch (method.toUpperCase()) {
    case "POST": return "is-post";
    case "PUT":
    case "PATCH": return "is-write";
    case "DELETE": return "is-delete";
    case "OPTIONS":
    case "HEAD": return "is-weak";
    default: return "is-get";
  }
}

function statusClass(status?: number) {
  if (status === undefined) return "";
  if (status >= 500) return "is-error";
  if (status >= 400) return "is-warn";
  if (status >= 200 && status < 300) return "is-ok";
  return "";
}

function sameMatch(rule: MockRule, flow: { method: string; url: string }) {
  const location = flowLocation(flow.url);
  return rule.match.method.toUpperCase() === flow.method.toUpperCase() &&
    rule.match.host === location.host.replace(/:\d+$/, "") &&
    rule.match.path === location.path.split("?")[0];
}

function copyText(value: string, message = "已复制") {
  void navigator.clipboard.writeText(value).then(
    () => toast(message, "ok"),
    () => toast("复制失败", "err"),
  );
}

export function NetworkPage({
  workspace,
  devices,
  sessions,
  deviceId,
  online,
  perform,
}: {
  workspace: string;
  devices: Device[];
  sessions: Session[];
  online: boolean;
  perform: Perform;
  deviceId?: string;
}) {
  const { setPage } = useStudio();
  const deviceFilter = deviceId ?? "";
  const [mainTab, setMainTab] = useState<"traffic" | "rules">("traffic");
  const [library, setLibrary] = useState<MockLibrary | null>(null);
  const [libraryError, setLibraryError] = useState("");
  const [selectedRuleId, setSelectedRuleId] = useState("");
  const [selectedFlowId, setSelectedFlowId] = useState("");
  const [selectedSessionId, setSelectedSessionId] = useState("");
  const [flowQuery, setFlowQuery] = useState("");
  const [activeFlowQuery, setActiveFlowQuery] = useState("");
  const [flows, setFlows] = useState<FlowSummaryWithTiming[]>([]);
  const [flowsLoading, setFlowsLoading] = useState(false);
  const [flowsError, setFlowsError] = useState("");
  const [mockingFlow, setMockingFlow] = useState("");
  const [ruleQuery, setRuleQuery] = useState("");
  const [onlyEnabled, setOnlyEnabled] = useState(false);
  const [fileChanged, setFileChanged] = useState(false);
  const [editorEpoch, setEditorEpoch] = useState(0);
  const [dialog, setDialog] = useState<
    | { kind: "scene-new" | "scene-rename"; value: string }
    | { kind: "rule-rename" | "rule-delete"; value: string; rule: MockRule }
    | null
  >(null);
  const [dialogBusy, setDialogBusy] = useState(false);
  const [caOpen, setCAOpen] = useState(false);
  const [ca, setCA] = useState("");
  const [caBusy, setCABusy] = useState(false);
  const [mockedByFlow, setMockedByFlow] = useState<Record<string, string>>({});
  const [captureBusy, setCaptureBusy] = useState(false);
  const pausedSelections = useRef<MockScene["selections"] | null>(null);

  const workspaceSessions = sessions.filter((session) => session.workspaceId === workspace);
  const currentSessions = workspaceSessions.filter((session) => session.state !== "ended");
  const filteredSessions = currentSessions.filter((item) => !deviceFilter ||
    (deviceFilter === "__local__" ? !item.deviceId : item.deviceId === deviceFilter));
  const flowSessions = deviceFilter ? filteredSessions : currentSessions;
  const session = filteredSessions.find((item) => item.sessionId === selectedSessionId) ?? filteredSessions[0] ?? null;
  const onlineDevices = devices.filter((device) => device.presence?.status === "present");
  const macSession = currentSessions.find((item) => !item.deviceId || item.address === macAddress) ?? null;
  const knownDeviceIds = new Set(devices.map((device) => device.deviceId));
  const deviceIds = [
    ...onlineDevices.map((device) => device.deviceId),
    ...currentSessions.flatMap((item) => item.deviceId && !knownDeviceIds.has(item.deviceId) ? [item.deviceId] : []),
  ].filter((value, index, all) => all.indexOf(value) === index);
  const captureRows = [
    ...deviceIds.map((id) => {
      const device = devices.find((item) => item.deviceId === id);
      const active = currentSessions.find((item) => item.deviceId === id) ?? null;
      return {
        key: id,
        deviceId: id,
        name: deviceLabel(device, id),
        address: device?.proxy?.address ?? active?.address ?? "代理地址待准备",
        active,
        device,
      };
    }),
    { key: "__local__", deviceId: "", name: "Mac 本机", address: macSession?.address ?? macAddress, active: macSession, device: undefined },
  ];
  const scene = library ? activeScene(library) : null;
  const selectedRule = library?.rules.find((rule) => rule.ruleId === selectedRuleId) ?? null;
  const summary = flows.find((flow) => flow.flowId === selectedFlowId) ?? null;

  useEffect(() => {
    if (!selectedSessionId || !filteredSessions.some((item) => item.sessionId === selectedSessionId)) {
      setSelectedSessionId(filteredSessions[0]?.sessionId ?? "");
    }
  }, [workspace, deviceFilter, sessions.map((item) => `${item.sessionId}:${item.state}`).join(",")]);

  useEffect(() => {
    setSelectedSessionId("");
    setSelectedFlowId("");
    setSelectedRuleId("");
  }, [deviceId]);

  useEffect(() => {
    if (!workspace || !online) {
      setLibrary(null);
      return;
    }
    let active = true;
    setLibraryError("");
    void call("mock.library.get", workspace, {}).then((value) => {
      if (active) setLibrary(value);
    }).catch((reason) => {
      if (active) setLibraryError(reason instanceof Error ? reason.message : "Mock 规则读取失败");
    });
    return () => { active = false; };
  }, [workspace, online]);

  useEffect(() => {
    const timer = window.setTimeout(() => setActiveFlowQuery(flowQuery.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [flowQuery]);

  useEffect(() => {
    if (!workspace || !flowSessions.length || !online) {
      setFlows([]);
      return;
    }
    let active = true;
    setFlowsLoading(true);
    setFlowsError("");
    void Promise.all(flowSessions.map((item) => call("network.flows", workspace, {
      sessionId: item.sessionId,
      limit: 100,
      ...(activeFlowQuery ? { text: activeFlowQuery } : {}),
    }))).then((pages) => {
      if (active) setFlows(mergeFlowPages(pages.map((value) => value.flows as FlowSummaryWithTiming[])));
    }).catch((reason) => {
      if (active) setFlowsError(reason instanceof Error ? reason.message : "流量读取失败");
    }).finally(() => {
      if (active) setFlowsLoading(false);
    });
    return () => { active = false; };
  }, [workspace, flowSessions.map((item) => item.sessionId).join(","), online, activeFlowQuery]);

  function applyResult(result: MockLibraryWriteResult) {
    setLibrary(result.library);
    setFileChanged(false);
  }

  async function reloadLibrary() {
    if (!workspace) return;
    try {
      setLibrary(await call("mock.library.get", workspace, {}));
      setFileChanged(false);
      setEditorEpoch((value) => value + 1);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "重新加载失败", "err");
    }
  }

  async function activateScene(sceneId: string) {
    if (!library || sceneId === library.activeSceneId) return;
    try {
      const result = await call("mock.scene.activate", workspace, { expectedHash: library.scenesHash, sceneId });
      applyResult(result);
      toast("已切换场景", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "切换场景失败", "err");
    }
  }

  async function saveScene(next: MockScene, message: string) {
    if (!library) return;
    try {
      const result = await call("mock.scene.save", workspace, { expectedHash: library.scenesHash, scene: next });
      applyResult(result);
      toast(message, "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "场景保存失败", "err");
    }
  }

  async function pauseOrResumeAll() {
    if (!scene) return;
    const enabled = Object.values(scene.selections).some((value) => typeof value === "string");
    if (enabled) {
      pausedSelections.current = { ...scene.selections };
      await saveScene({ ...scene, selections: {} }, "已暂停全部规则");
    } else {
      const selections: MockScene["selections"] = { ...(pausedSelections.current ?? {}) };
      for (const rule of library?.rules ?? []) {
        if (rule.responses.length && !Object.hasOwn(selections, rule.ruleId)) selections[rule.ruleId] = rule.responses[0].responseId;
      }
      await saveScene({ ...scene, selections }, "已恢复全部规则");
    }
  }

  async function toggleRule(rule: MockRule, enabled: boolean) {
    if (!library) return;
    const responseId = enabled ? (selectedResponseId(scene, rule.ruleId) ?? rule.responses[0]?.responseId ?? null) : null;
    try {
      const result = await call("mock.select", workspace, { expectedHash: library.scenesHash, ruleId: rule.ruleId, responseId });
      applyResult(result);
      toast(enabled ? `已开启 ${rule.name || rule.match.path}` : `已暂停 ${rule.name || rule.match.path}`, "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "切换规则失败", "err");
    }
  }

  async function selectResponse(rule: MockRule, responseId: string | null) {
    if (!library) return;
    try {
      const result = await call("mock.select", workspace, { expectedHash: library.scenesHash, ruleId: rule.ruleId, responseId });
      applyResult(result);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "选择响应失败", "err");
    }
  }

  async function starRule(rule: MockRule) {
    if (!library) return;
    try {
      const result = await call("mock.rule.save", workspace, {
        expectedHash: rule.hash ?? "",
        rule: { ...rule, starred: !rule.starred },
      });
      applyResult(result);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "星标失败", "err");
    }
  }

  async function duplicateResponse(rule: MockRule) {
    if (!library) return;
    const responseId = selectedResponseId(scene, rule.ruleId);
    const response = rule.responses.find((item) => item.responseId === responseId);
    if (!response) {
      toast("先选择一份响应", "err");
      return;
    }
    const before = new Set(rule.responses.map((item) => item.responseId));
    try {
      const result = await call("mock.rule.save", workspace, {
        expectedHash: rule.hash ?? "",
        rule: {
          ...rule,
          responses: [...rule.responses, { ...response, responseId: "", name: `${response.name} 副本` }],
        },
      });
      const updated = result.library.rules.find((item) => item.ruleId === rule.ruleId);
      const added = updated?.responses.find((item) => !before.has(item.responseId));
      if (updated && added) {
        const selected = await call("mock.select", workspace, {
          expectedHash: result.library.scenesHash,
          ruleId: rule.ruleId,
          responseId: added.responseId,
        });
        applyResult(selected);
      } else {
        applyResult(result);
      }
      toast("已复制为新响应", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "复制响应失败", "err");
    }
  }

  async function deleteRule(rule: MockRule) {
    try {
      const result = await call("mock.rule.delete", workspace, { expectedHash: rule.hash ?? "", ruleId: rule.ruleId });
      applyResult(result);
      if (selectedRuleId === rule.ruleId) setSelectedRuleId("");
      toast("规则已删除", "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "删除规则失败", "err");
    }
  }

  function handleRuleAction(rule: MockRule, action: RuleAction) {
    if (action === "duplicate") void duplicateResponse(rule);
    else if (action === "delete") setDialog({ kind: "rule-delete", value: rule.name ?? "", rule });
    else setDialog({ kind: "rule-rename", value: rule.name ?? "", rule });
  }

  async function submitDialog() {
    if (!dialog || dialogBusy) return;
    setDialogBusy(true);
    try {
      if (dialog.kind === "scene-new") {
        const next: MockScene = { sceneId: "", name: dialog.value.trim(), selections: {} };
        if (!next.name) throw new Error("请输入场景名称");
        let result = await call("mock.scene.save", workspace, { expectedHash: library?.scenesHash ?? "", scene: next });
        const created = result.library.scenes.find((item) => !library?.scenes.some((old) => old.sceneId === item.sceneId));
        if (created) result = await call("mock.scene.activate", workspace, { expectedHash: result.library.scenesHash, sceneId: created.sceneId });
        applyResult(result);
        toast(`已创建场景 ${next.name}`, "ok");
      } else if (dialog.kind === "scene-rename") {
        if (!scene) return;
        await saveScene({ ...scene, name: dialog.value.trim() }, "场景已重命名");
      } else if (dialog.kind === "rule-rename") {
        const result = await call("mock.rule.save", workspace, {
          expectedHash: dialog.rule.hash ?? "",
          rule: { ...dialog.rule, name: dialog.value.trim() },
        });
        applyResult(result);
        toast("规则已重命名", "ok");
      } else if (dialog.kind === "rule-delete") {
        await deleteRule(dialog.rule);
      }
      setDialog(null);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "操作失败", "err");
    } finally {
      setDialogBusy(false);
    }
  }

  async function mockFlow(flow: NetworkFlowSummary) {
    if (!library || mockingFlow) return;
    setMockingFlow(flow.flowId);
    try {
      const existing = library.rules.find((rule) => sameMatch(rule, { method: flow.methodPreview, url: flow.urlPreview }));
      const before = new Set(existing?.responses.map((item) => item.responseId) ?? []);
      let result = await call("mock.fromFlow", workspace, {
        expectedHash: existing ? existing.hash ?? "" : library.scenesHash,
        flowId: flow.flowId,
        ...(existing ? { ruleId: existing.ruleId } : {}),
      });
      let ruleId = existing?.ruleId ?? "";
      let responseId = "";
      if (!ruleId) {
        ruleId = result.library.rules.find((rule) => !library.rules.some((old) => old.ruleId === rule.ruleId))?.ruleId ?? "";
        responseId = result.library.rules.find((rule) => rule.ruleId === ruleId)?.responses.at(-1)?.responseId ?? "";
      } else {
        const updated = result.library.rules.find((rule) => rule.ruleId === ruleId);
        responseId = updated?.responses.find((item) => !before.has(item.responseId))?.responseId ?? "";
        if (responseId) {
          result = await call("mock.select", workspace, {
            expectedHash: result.library.scenesHash,
            ruleId,
            responseId,
          });
        }
      }
      applyResult(result);
      if (ruleId) {
        setSelectedRuleId(ruleId);
        setSelectedFlowId("");
        setMockedByFlow((previous) => ({ ...previous, [flow.flowId]: ruleId }));
      }
      toast(`已生效到 ${result.applied.length} 台设备`, "ok");
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "Mock 这个失败", "err");
    } finally {
      setMockingFlow("");
    }
  }

  async function patchField(pointer: string, value: unknown) {
    if (!library || !summary) throw new Error("当前流量的 Mock 规则不可用");
    const existing = ruleForFlow(library, summary);
    const before = new Set(existing?.responses.map((item) => item.responseId) ?? []);
    let result = await call("mock.fromFlowField", workspace, {
      expectedHash: existing ? existing.hash ?? "" : library.scenesHash,
      flowId: summary.flowId,
      fieldPath: pointer,
      value,
      ...(existing ? { ruleId: existing.ruleId } : {}),
    });
    let ruleId = existing?.ruleId ?? "";
    if (!ruleId) ruleId = result.library.rules.find((rule) => !library.rules.some((old) => old.ruleId === rule.ruleId))?.ruleId ?? "";
    else {
      const updated = result.library.rules.find((rule) => rule.ruleId === ruleId);
      const responseId = updated?.responses.find((item) => !before.has(item.responseId))?.responseId;
      if (responseId) {
        result = await call("mock.select", workspace, {
          expectedHash: result.library.scenesHash,
          ruleId,
          responseId,
        });
      }
    }
    applyResult(result);
    if (ruleId) setSelectedRuleId(ruleId);
    toast(`字段已写入 Mock · 已生效到 ${result.applied.length} 台设备`, "ok");
  }

  async function openCapture(deviceId: string) {
    if (captureBusy) return;
    setCaptureBusy(true);
    try {
      const value = await perform(() => call("network.open", workspace, deviceId ? { deviceId } : {}));
      if (value) setSelectedSessionId(value.sessionId);
    } finally {
      setCaptureBusy(false);
    }
  }

  async function closeCapture(sessionId: string) {
    await perform(() => call("network.close", workspace, { sessionId }));
  }

  async function openCA() {
    setCAOpen(true);
    if (ca || caBusy) return;
    setCABusy(true);
    try {
      setCA((await call("network.ca", workspace)).pem);
    } catch {
      setCAOpen(false);
      toast("证书读取失败", "err");
    } finally {
      setCABusy(false);
    }
  }

  function downloadCA() {
    if (!ca) return;
    const url = URL.createObjectURL(new Blob([ca], { type: "application/x-pem-file" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = "vilox-ca.pem";
    anchor.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }

  const ruleCount = library?.rules.length ?? 0;
  const dialogTitle = dialog ? {
    "scene-new": "新建场景",
    "scene-rename": "重命名场景",
    "rule-rename": "重命名规则",
    "rule-delete": "删除规则",
  }[dialog.kind] : "";

  function toggleDeviceFilter(key: string) {
    const next = deviceFilter === key ? "" : key;
    if (next) setPage("network", { deviceId: next });
    else setPage("network");
  }

  function toggleCapture(row: typeof captureRows[number]) {
    if (row.active) {
      void closeCapture(row.active.sessionId);
      return;
    }
    setPage("network", { deviceId: row.key });
    void openCapture(row.deviceId);
  }

  return <>
    <div className="network-page mock-capture-page">
      {!workspace ? <EmptyState
        icon={<RadioTower size={32} strokeWidth={1.75} />}
        title="选择或创建工作区后开始抓包"
        description="从左上角选择已有工作区，或新建一个。"
        action={<Button variant="primary" onClick={() => document.querySelector<HTMLButtonElement>(".workspace-menu .ui-menu-trigger")?.click()}>新建工作区</Button>}
      /> : <div className="mock-capture-layout">
        <aside className="mock-rail" aria-label="抓包设备和场景">
          <header className="mock-rail-head">
            <div><RadioTower size={15} strokeWidth={1.75} /><h1>抓包</h1></div>
          </header>
          <div className="mock-rail-scroll">
            <div className="mock-rail-label">设备 <span>{captureRows.length}</span></div>
            {captureRows.map((row) => {
              const present = !row.device || row.device.presence?.status === "present";
              return <div className={"mock-device-card" + (row.active ? " is-active" : "") + (deviceFilter === row.key ? " is-selected" : "")}
                key={row.key} role="button" tabIndex={0}
                onClick={() => toggleDeviceFilter(row.key)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" || event.key === " ") {
                    event.preventDefault();
                    toggleDeviceFilter(row.key);
                  }
                }}>
                <div className="mock-device-top">
                  <div>
                    <strong>{row.name}</strong>
                    <StatusDot tone={row.active ? "info" : "muted"} label={row.active ? "抓包中" : "未抓包"} />
                  </div>
                  <Button size="sm" variant={row.active ? "ghost" : "secondary"} disabled={!online || captureBusy || (!row.active && !present)}
                    icon={row.active ? <Square size={14} strokeWidth={1.75} /> : <Play size={14} strokeWidth={1.75} />}
                    onClick={(event) => { event.stopPropagation(); toggleCapture(row); }}>
                    {row.active ? "停止" : "开始"}
                  </Button>
                </div>
                <button type="button" className="mock-device-address" title="复制代理地址"
                  onClick={(event) => { event.stopPropagation(); copyText(row.address, "已复制代理地址"); }}>
                  {row.address}
                </button>
              </div>;
            })}
            {!captureRows.length && <p className="mock-rail-empty">暂无设备</p>}

            <div className="mock-rail-label">证书</div>
            <div className="mock-rail-tools">
              <button type="button" className="mock-text-button" disabled={!online || caBusy} onClick={() => void openCA()}>
                <Globe2 size={14} strokeWidth={1.75} />{caBusy ? "读取中…" : "查看 CA"}
              </button>
              <button type="button" className="mock-text-button" disabled={!ca} onClick={downloadCA}>
                <Download size={14} strokeWidth={1.75} />下载
              </button>
            </div>
          </div>
        </aside>

        <section className="mock-center" aria-label="流量与 Mock 规则">
          <div className="mock-topbar">
            <Tabs items={[{ id: "traffic", label: "流量", count: flows.length }, { id: "rules", label: "Mock 规则", count: ruleCount }]}
              value={mainTab} onChange={(id) => {
                setMainTab(id as "traffic" | "rules");
                if (id === "rules") setSelectedFlowId("");
                else setSelectedRuleId("");
              }} />
            <span className="mock-toolbar-spacer" />
            {libraryError && <span className="mock-inline-error">{libraryError}</span>}
            <EnvironmentTag workspace={workspace} online={online} />
          </div>

          {mainTab === "traffic" ? <>
            <div className="mock-flow-toolbar">
              <label className="mock-search">
                <Search size={14} strokeWidth={1.75} />
                <input type="search" value={flowQuery} placeholder="搜索 URL 或正文"
                  aria-label="搜索流量"
                  onChange={(event) => setFlowQuery(event.target.value)} />
                {flowQuery && <button type="button" aria-label="清除搜索" onClick={() => setFlowQuery("")}><X size={14} strokeWidth={1.75} /></button>}
              </label>
              <span className="mock-flow-status">
                {flowSessions.length ? <>
                  <StatusDot tone={flowSessions.length === 1 && session?.state === "paused" ? "warn" : "info"}
                    label={flowSessions.length === 1 && session?.state === "paused" ? "已暂停" : "抓包中"} />
                  {flowSessions.length === 1 && session
                    ? <button type="button" onClick={() => copyText(session.address, "已复制代理地址")}>{session.address}</button>
                    : <span>{flowSessions.length} 个会话</span>}
                </> : "未选择抓包会话"}
              </span>
              <button type="button" className="mock-icon-button" title="刷新流量" aria-label="刷新流量" disabled={!flowSessions.length || flowsLoading}
                onClick={() => {
                  if (!flowSessions.length) return;
                  setFlowsLoading(true);
                  void Promise.all(flowSessions.map((item) => call("network.flows", workspace, {
                    sessionId: item.sessionId,
                    limit: 100,
                    ...(activeFlowQuery ? { text: activeFlowQuery } : {}),
                  }))).then((pages) => setFlows(mergeFlowPages(pages.map((value) => value.flows as FlowSummaryWithTiming[]))))
                    .catch((reason) => setFlowsError(reason instanceof Error ? reason.message : "流量读取失败"))
                    .finally(() => setFlowsLoading(false));
                }}>
                <RefreshCw size={14} strokeWidth={1.75} />
              </button>
            </div>
            <div className="mock-flow-table-wrap">
              {flowsError && <p className="mock-inline-error">{flowsError}</p>}
              <table className="mock-flow-table">
                <thead><tr>
                  <th>方法</th><th>状态</th><th>Host</th><th>Path</th><th>耗时</th><th>大小</th><th aria-label="操作" />
                </tr></thead>
                <tbody>
                  {flows.map((flow) => {
                    const location = flowLocation(flow.urlPreview);
                    const rule = library ? ruleForFlow(library, flow) : null;
                    const mockedRuleId = mockedByFlow[flow.flowId] || flow.ruleIdPreview;
                    const mockedRule = rule ?? library?.rules.find((item) => item.ruleId === mockedRuleId);
                    return <tr key={flow.flowId}
                      className={selectedFlowId === flow.flowId ? "is-selected" : ""}
                      tabIndex={0}
                      onClick={() => { setSelectedFlowId(flow.flowId); setSelectedRuleId(""); }}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          setSelectedFlowId(flow.flowId);
                          setSelectedRuleId("");
                        }
                      }}>
                      <td><span className={"mock-method " + methodClass(flow.methodPreview)}>{flow.methodPreview}</span></td>
                      <td><span className={"mock-status " + statusClass(flow.status)}>{flow.status ?? "—"}</span></td>
                      <td className="mock-cell-host" title={location.host}>{location.host}</td>
                      <td className="mock-cell-path" title={location.path}>
                        <span>{location.path}{flow.urlTruncated ? "…" : ""}</span>
                        {mockedRuleId && <small><BracesMark />Mock{mockedRule ? ` · ${mockedRule.name || mockedRule.match.path}` : ""}</small>}
                      </td>
                      <td className="mock-cell-number">{timing(flow)}</td>
                      <td className="mock-cell-number">{size(flow)}</td>
                      <td className="mock-row-actions">
                        <button type="button" className="mock-mock-this" disabled={mockingFlow === flow.flowId || !online}
                          onClick={(event) => { event.stopPropagation(); void mockFlow(flow); }}>
                          {mockingFlow === flow.flowId ? "创建中…" : "Mock 这个"}
                        </button>
                      </td>
                    </tr>;
                  })}
                </tbody>
              </table>
              {!flows.length && !flowsLoading && <div className="mock-flow-empty">
                <FileJson size={28} strokeWidth={1.5} />
                <strong>{activeFlowQuery ? "没有匹配的流量" : session ? "等待请求" : deviceFilter ? "这台设备还没有抓包会话" : "先开始抓包"}</strong>
                <span>{activeFlowQuery ? "换个关键词，搜索会同时匹配正文。" : session ? "设备上的请求会实时出现在这里。" : deviceFilter ? "从设备控制台打开这台设备的抓包，或在左侧开始抓包。" : "在左侧选择设备或 Mac 本机。"}</span>
              </div>}
              {flowsLoading && !flows.length && <div className="mock-detail-skeleton"><span /><span /><span /></div>}
            </div>
            <footer className="mock-flow-foot">
              <span>{flows.length ? `${flows.length} 条请求` : "0 条请求"}</span>
              <span>悬停请求行，点“Mock 这个”创建规则</span>
            </footer>
          </> : <>
            {library ? <>
              <MockSceneBar library={library} query={ruleQuery} onlyEnabled={onlyEnabled}
                onQuery={setRuleQuery} onOnlyEnabled={setOnlyEnabled}
                onActivate={(sceneId) => void activateScene(sceneId)}
                onNew={() => setDialog({ kind: "scene-new", value: `场景 ${(library.scenes.length + 1)}` })}
                onRename={() => setDialog({ kind: "scene-rename", value: scene?.name ?? "" })}
                onPauseAll={() => void pauseOrResumeAll()}
                onResumeAll={() => void pauseOrResumeAll()} />
              <div className="mock-rule-list-scroll">
                <MockRuleList library={library} query={ruleQuery} onlyEnabled={onlyEnabled}
                  selectedRuleId={selectedRuleId}
                  onSelect={(ruleId) => { setSelectedRuleId(ruleId); setSelectedFlowId(""); }}
                  onToggleRule={(rule, enabled) => void toggleRule(rule, enabled)}
                  onResponse={(rule, responseId) => void selectResponse(rule, responseId)}
                  onStar={(rule) => void starRule(rule)}
                  onAction={handleRuleAction} />
              </div>
            </> : <div className="mock-flow-empty"><FileJson size={28} strokeWidth={1.5} /><strong>正在读取 Mock 规则</strong><span>{libraryError || "规则来自工作区的 mocks/ 目录。"}</span></div>}
          </>}
        </section>

        <aside className="mock-right" aria-label="详情与规则编辑">
          {selectedRule && library ? <MockRuleEditor
            key={`${selectedRule.ruleId}:${editorEpoch}`}
            rule={selectedRule}
            workspace={workspace}
            online={online}
            fileChanged={fileChanged}
            onReload={() => void reloadLibrary()}
            onFileChanged={() => setFileChanged(true)}
            onResult={applyResult}
            onClose={() => setSelectedRuleId("")}
          /> : summary ? <FlowInspector
            key={summary.flowId}
            summary={summary}
            workspace={workspace}
            online={online}
            library={library}
            onPatchField={patchField}
          /> : <div className="mock-right-empty">
            <FileJson size={30} strokeWidth={1.5} />
            <strong>选择一条请求或规则</strong>
            <span>请求详情、原始/Mock 响应对照和规则编辑会显示在这里。</span>
            <div className="mock-empty-actions">
              <button type="button" className="mock-text-button" onClick={() => { setMainTab("traffic"); setSelectedRuleId(""); }}>看流量</button>
              <button type="button" className="mock-text-button" onClick={() => { setMainTab("rules"); setSelectedFlowId(""); }}>看 Mock 规则</button>
            </div>
          </div>}
        </aside>
      </div>}
    </div>
    <Dialog open={!!dialog} onClose={() => !dialogBusy && setDialog(null)} title={dialogTitle}
      footer={<>
        <Button size="sm" disabled={dialogBusy} onClick={() => setDialog(null)}>取消</Button>
        <Button size="sm" variant={dialog?.kind === "rule-delete" ? "danger" : "primary"} disabled={dialogBusy || (!!dialog && dialog.kind !== "rule-delete" && !dialog.value.trim())}
          onClick={() => void submitDialog()}>
          {dialogBusy ? "处理中…" : dialog?.kind === "rule-delete" ? "删除" : "保存"}
        </Button>
      </>}>
      {dialog?.kind === "rule-delete"
        ? <p>删除“{dialog.rule.name || dialog.rule.match.path}”及它的全部响应？此操作会立即生效。</p>
        : <label className="mock-dialog-field">
          <span>{dialog?.kind === "scene-new" || dialog?.kind === "scene-rename" ? "场景名称" : "规则名称"}</span>
          <input autoFocus value={dialog?.value ?? ""} onChange={(event) => dialog && setDialog({ ...dialog, value: event.target.value })}
            onKeyDown={(event) => { if (event.key === "Enter") void submitDialog(); }} />
        </label>}
    </Dialog>
    <Dialog open={caOpen} onClose={() => setCAOpen(false)} title="CA 证书"
      footer={<>
        {ca && <Button size="sm" icon={<Copy size={14} strokeWidth={1.75} />} onClick={() => copyText(ca, "已复制 CA 证书")}>复制</Button>}
        <Button size="sm" disabled={!ca} icon={<Download size={14} strokeWidth={1.75} />} onClick={downloadCA}>下载</Button>
        <Button size="sm" variant="primary" onClick={() => setCAOpen(false)}>完成</Button>
      </>}>
      <pre className="mock-ca">{caBusy && !ca ? "正在读取证书…" : ca || "当前连接未提供证书。"}</pre>
    </Dialog>
  </>;
}

function BracesMark() {
  return <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true"><path d="M8 3H7a2 2 0 0 0-2 2v5a2 2 0 0 1-2 2 2 2 0 0 1 2 2v5a2 2 0 0 0 2 2h1" /><path d="M16 3h1a2 2 0 0 1 2 2v5a2 2 0 0 0 2 2 2 2 0 0 0-2 2v5a2 2 0 0 1-2 2h-1" /></svg>;
}
