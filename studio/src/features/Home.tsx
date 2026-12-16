import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  LoaderCircle,
  MonitorSmartphone,
  Network,
  Smartphone,
  SquareCheckBig,
} from "lucide-react";
import { isRunActive, runNeedsAttention } from "../run-submission";
import { useStudio } from "../StudioContext";
import { runStatus, type RunSummary } from "../studio-state";
import { Badge, Button, PageHeader, Select } from "../ui";
import { ConversationEntry, ConversationError } from "./home/Conversation";
import { DraftReview } from "./home/DraftReview";
import type { AgentSession } from "./home/agentAdapter";
import { SessionActions } from "./home/SessionActions";
import { FeedbackPanel } from "./home/FeedbackPanel";
import { FirstRun } from "./home/FirstRun";
import { ModelSwitcher, type ModelSwitcherStatus } from "./home/ModelSwitcher";
import { ModelUsage } from "./home/ModelUsage";
import {
  type HomeConversationEntry,
  type HomeDemonstrateAction,
  type HomeDemonstration,
  type HomeModelCall,
} from "./home/session";
import type { HomeSessionsController } from "./home/useHomeSessions";
import "../styles/home.css";
import "./home/ai-conversation.css";

/* 能力入口。这是 vilox 的"写文档/做表格/截图识别":一句话告诉第一次
   用的人这个产品能干什么,点击即带出一句话到输入框。图标不是装饰,
   是动作的类型。 */
const CAPABILITIES = [
  { icon: SquareCheckBig, label: "验证功能", prompt: "验证登录页验证码错误提示" },
  { icon: MonitorSmartphone, label: "跑一遍冒烟", prompt: "在这台设备上跑一遍首页冒烟" },
  { icon: Network, label: "抓包生成 Mock", prompt: "抓一次下单请求,生成 Mock" },
];

const EXAMPLES = [
  "暂停页价格为 0 时购买按钮应隐藏",
  "连点三次收藏按钮,状态不应错乱",
  "抓一遍首页 Feed 的完整链路,把 499 的接口 Mock 成 200",
];

function platformLabel(platform: string) {
  if (platform === "android") return "Android";
  if (platform === "ios") return "iOS";
  return "HarmonyOS";
}

function deviceLabel(device: { name: string; platform: string; state: string }) {
  const state = device.state === "running"
    ? "占用中"
    : device.state === "needsPrepare"
      ? "需准备"
      : device.state === "error"
        ? "出错"
        : "空闲";
  return `${device.name} · ${platformLabel(device.platform)} · ${state}`;
}

function runTitle(run: RunSummary) {
  const first = run.caseTitles?.[0] ?? run.cases[0] ?? run.kind;
  const extra = run.cases.length > 1 ? ` 等 ${run.cases.length} 条` : "";
  return first + extra;
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function attachmentKey(workspaceId: string, sessionId: string) {
  return `${workspaceId}\u0000${sessionId}`;
}

function mainModelBlocker({
  online,
  adapterAvailable,
  workspace,
  sessionId,
  mainConnectionLoaded,
  mainConnectionId,
  status,
}: {
  online: boolean;
  adapterAvailable: boolean;
  workspace: string;
  sessionId: string;
  mainConnectionLoaded: boolean;
  mainConnectionId: string;
  status?: ModelSwitcherStatus;
}) {
  if (!online) return "";
  if (!workspace) return "请先选择工作区。";
  if (!adapterAvailable) return "会话执行器尚未接入，暂时不能发送。";
  if (sessionId && !mainConnectionLoaded) return "正在读取本次会话主模型…";
  if (!status || status.loadState === "idle" || status.loadState === "loading") {
    return "正在读取模型配置，暂时不能发送。";
  }
  if (status.loadState === "error") return "模型配置读取失败，请前往设置检查。";
  const effectiveId = sessionId
    ? mainConnectionId || status.defaultConnectionId
    : mainConnectionId;
  if (!effectiveId) {
    return sessionId
      ? "工作区尚未配置可用的主模型，请前往设置。"
      : "请先选择本次会话主模型。";
  }
  if (!status.connectionIds.includes(effectiveId)) {
    return sessionId
      ? "本次会话的主模型连接不可用，请新建会话。"
      : "本次会话主模型不可用，请重新选择。";
  }
  return "";
}

function conversationBlocks(entries: HomeConversationEntry[]) {
  type ToolEntry = Extract<HomeConversationEntry, { kind: "tool" }>;
  const blocks: (HomeConversationEntry | ToolEntry[])[] = [];
  for (const entry of entries) {
    if (entry.kind === "tool" && entry.status === "ok") {
      const previous = blocks.at(-1);
      if (Array.isArray(previous)) previous.push(entry);
      else blocks.push([entry]);
    } else {
      blocks.push(entry);
    }
  }
  return blocks;
}

interface HomeProps {
  controller: HomeSessionsController;
  onCreateWorkspace: () => void;
}

interface ActiveDemonstration extends HomeDemonstration {
  key: string;
}

export function Home({ controller, onCreateWorkspace }: HomeProps) {
  const studio = useStudio();
  const { online, workspace, workspaceInfo, devices, route, runs } = studio;
  const {
    adapter,
    sessionId,
    setSessionId,
    mainConnectionId,
    mainConnectionLoaded,
    setMainConnectionId,
    setSessionMainConnection,
    refreshList,
    setOpeningId,
  } = controller;
  const [chatOpen, setChatOpen] = useState(false);
  const [deviceId, setDeviceId] = useState(route.deviceId);
  const [text, setText] = useState("");
  const [panel, setPanel] = useState<"feedback" | "review">();
  const [returnHash, setReturnHash] = useState("");
  const draftKey = `vilox:composer:${workspace}:${sessionId}`;
  useLayoutEffect(() => {
    setPanel(undefined);
    setReturnHash("");
    if (!workspace) return;
    const key = `vilox:ask:${workspace}`;
    const previous = sessionStorage.getItem(draftKey) ?? "";
    const raw = sessionStorage.getItem(key);
    if (!raw) {
      setText(previous);
      if (previous) setChatOpen(true);
      return;
    }
    sessionStorage.removeItem(key);
    const incoming = JSON.parse(raw) as { text?: string; returnHash?: string };
    if (incoming.returnHash?.startsWith("#/")) setReturnHash(incoming.returnHash);
    const next = [previous, incoming.text].filter(Boolean).join("\n");
    sessionStorage.setItem(draftKey, next);
    setText(next);
    setChatOpen(true);
  }, [workspace, draftKey]);
  const [entries, setEntries] = useState<HomeConversationEntry[]>([]);
  const [sending, setSending] = useState(false);
  const [snapshot, setSnapshot] = useState<{ key: string; session: AgentSession }>();
  const progress = snapshot?.key === attachmentKey(workspace, sessionId) ? snapshot.session : undefined;
  const [stopping, setStopping] = useState(false);
  const followLatest = useRef(true);
  const [unread, setUnread] = useState(false);
  const [confirming, setConfirming] = useState("");
  const [demonstrating, setDemonstrating] = useState("");
  const [demonstration, setDemonstration] = useState<ActiveDemonstration>();
  const [modelCallState, setModelCallState] = useState<{ key: string; calls: HomeModelCall[] }>({
    key: "",
    calls: [],
  });
  const [error, setError] = useState("");
  const [modelSwitcherStatus, setModelSwitcherStatus] = useState<ModelSwitcherStatus>();
  const composer = useRef<HTMLTextAreaElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const dispose = useRef<() => void>(() => {});
  // Subscription callbacks can outlive the render that started them. Check
  // the committed selection before touching the visible conversation.
  const activeSelection = useRef({ sessionId, workspace, adapter });
  const activeUsageKey = workspace && sessionId ? attachmentKey(workspace, sessionId) : "";
  const modelCalls = activeUsageKey && modelCallState.key === activeUsageKey
    ? modelCallState.calls
    : [];

  useLayoutEffect(() => {
    activeSelection.current = { sessionId, workspace, adapter };
  }, [sessionId, workspace, adapter]);

  useLayoutEffect(() => {
    setModelCallState(current => (
      current.key === activeUsageKey ? current : { key: activeUsageKey, calls: [] }
    ));
  }, [activeUsageKey]);

  function isCurrentSelection(
    targetSessionId: string,
    targetWorkspace: string,
    targetAdapter = adapter,
  ) {
    const active = activeSelection.current;
    return active.sessionId === targetSessionId
      && active.workspace === targetWorkspace
      && active.adapter === targetAdapter;
  }

  const device = devices.find(item => item.deviceId === deviceId);
  const preferredApp = device
    ? workspaceInfo?.apps?.[`${device.platform}:${device.kind}`] ?? workspaceInfo?.apps?.[device.platform] ?? ""
    : "";
  const sessionReady = online && adapter.available;
  const modelStatus = modelSwitcherStatus?.workspace === workspace
    ? modelSwitcherStatus
    : undefined;
  const modelBlocker = mainModelBlocker({
    online,
    adapterAvailable: adapter.available,
    workspace,
    sessionId,
    mainConnectionLoaded,
    mainConnectionId,
    status: modelStatus,
  });
  const canSend = adapter.available
    && online
    && Boolean(workspace)
    && !modelBlocker
    && Boolean(text.trim())
    && !sending
    && !demonstrating;
  const empty = entries.length === 0;
  const exampleCase = empty && !sessionId ? workspaceInfo?.exampleCase : undefined;
  const firstRun = chatOpen || text ? undefined : exampleCase;

  useEffect(() => {
    setChatOpen(false);
    setDemonstration(undefined);
    setDemonstrating("");
  }, [workspace, sessionId]);

  useEffect(() => {
    if (route.deviceId) setDeviceId(route.deviceId);
  }, [route.deviceId]);

  useEffect(() => {
    if (deviceId && !devices.some(item => item.deviceId === deviceId)) setDeviceId("");
  }, [devices, deviceId]);

  useEffect(() => {
    const element = scroller.current;
    if (!element) return;
    if (followLatest.current) element.scrollTop = element.scrollHeight;
    else setUnread(true);
  }, [entries, error]);

  useEffect(() => () => dispose.current(), []);

  function subscribeTo(
    id: string,
    targetAdapter = adapter,
    targetWorkspace = workspace,
  ) {
    dispose.current = targetAdapter.subscribe(
      id,
      entry => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        setEntries(current => {
          // Tool cards change state as the loop advances (running -> done);
          // the adapter republishes them under the same id, so merge by id
          // instead of blindly appending. Order is stable: a replaced entry
          // keeps its original position in the conversation.
          const index = current.findIndex(existing => existing.id === entry.id);
          if (index < 0) return [...current, entry];
          const next = [...current];
          next[index] = entry;
          return next;
        });
      },
      message => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        setError(message);
      },
      connectionId => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        setSessionMainConnection(id, targetWorkspace, connectionId);
      },
      next => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        const key = attachmentKey(targetWorkspace, id);
        setDemonstration(current => {
          if (!next) return current ? undefined : current;
          if (
            current?.key === key
            && current.pendingId === next.pendingId
            && current.screen.observationId === next.screen.observationId
          ) {
            return current;
          }
          return { key, ...next };
        });
      },
      calls => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        setModelCallState({ key: attachmentKey(targetWorkspace, id), calls });
      },
      session => {
        if (!isCurrentSelection(id, targetWorkspace, targetAdapter)) return;
        const key = attachmentKey(targetWorkspace, id);
        setSnapshot(current => current?.key === key && current.session.revision === session.revision
          ? current : { key, session });
      },
    );
  }

  // The sidebar drives sessionId: picking a history session sets it to the
  // engine id, starting a new one clears it. Home reacts to that single source
  // of truth — attaching and subscribing when an id appears, resetting the
  // conversation when it is cleared. The Engine owns the ID from the first message.
  const attachedRef = useRef("");
  useEffect(() => {
    followLatest.current = true;
    setUnread(false);
    if (!sessionId) {
      dispose.current();
      dispose.current = () => {};
      attachedRef.current = "";
      setEntries([]);
      setError("");
      return;
    }
    const key = workspace ? attachmentKey(workspace, sessionId) : "";
    if (key && attachedRef.current === key) return;
    dispose.current();
    dispose.current = () => {};
    attachedRef.current = "";
    if (!online || !adapter.available || !workspace) return;
    setEntries([]);
    let cancelled = false;
    setOpeningId(sessionId);
    setError("");
    void adapter.attach(sessionId, workspace)
      .then(() => {
        if (cancelled || !isCurrentSelection(sessionId, workspace, adapter)) return;
        attachedRef.current = key;
        dispose.current();
        setEntries([]);
        subscribeTo(sessionId, adapter, workspace);
      })
      .catch(reason => {
        if (!cancelled && isCurrentSelection(sessionId, workspace, adapter)) {
          setError(messageOf(reason));
        }
      })
      .finally(() => {
        if (!cancelled && isCurrentSelection(sessionId, workspace, adapter)) {
          setOpeningId("");
        }
      });
    return () => { cancelled = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, adapter, workspace, online]);

  function fillExample(value: string) {
    setText(value);
    sessionStorage.setItem(draftKey, value);
    composer.current?.focus();
  }

  async function send() {
    const value = text.trim();
    if (
      !online
      || !adapter.available
      || !value
      || !workspace
      || sending
      || demonstrating
      || modelBlocker
    ) return;
    const selectedMainConnectionId = mainConnectionId;
    setSending(true);
    setError("");
    setDemonstration(undefined);
    let id = sessionId;
    try {
      if (!id) {
        const created = await adapter.create({
          text: value,
          workspaceId: workspace,
          ...(deviceId ? { deviceId } : {}),
          ...(preferredApp ? { appId: preferredApp } : {}),
          mainConnectionId: selectedMainConnectionId,
        });
        if (
          activeSelection.current.sessionId !== ""
          || activeSelection.current.workspace !== workspace
          || activeSelection.current.adapter !== adapter
        ) return;
        id = created.sessionId;
        activeSelection.current = { sessionId: id, workspace, adapter };
        attachedRef.current = attachmentKey(workspace, id);
        setSessionId(id, selectedMainConnectionId);
        subscribeTo(id, adapter, workspace);
      } else {
        await adapter.send(id, value);
      }
      if (sessionStorage.getItem(draftKey)?.trim() === value) sessionStorage.removeItem(draftKey);
      if (isCurrentSelection(id, workspace, adapter)) {
        setText(current => current === value || current.trim() === value ? "" : current);
        followLatest.current = true;
      }
      if (
        activeSelection.current.workspace === workspace
        && activeSelection.current.adapter === adapter
      ) {
        refreshList();
      }
    } catch (reason) {
      if (
        activeSelection.current.workspace === workspace
        && activeSelection.current.adapter === adapter
        && activeSelection.current.sessionId === id
      ) {
        setError(messageOf(reason));
      }
    } finally {
      setSending(false);
    }
  }

  async function choose(entryId: string, optionId: string) {
    if (!online || !adapter.available || !sessionId || confirming || demonstrating) return;
    setConfirming(entryId);
    setError("");
    try {
      await adapter.confirm(sessionId, entryId, optionId);
      setEntries(current => current.map(entry =>
        entry.kind === "confirm" && entry.id === entryId
          ? { ...entry, resolvedOptionId: optionId }
          : entry));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setConfirming("");
    }
  }

  async function demonstrate(
    entryId: string,
    observationId: string,
    nodeRef: number,
    action: HomeDemonstrateAction,
  ) {
    if (
      !online
      || !adapter.available
      || !workspace
      || !sessionId
      || sending
      || confirming
      || demonstrating
    ) return;
    const active = demonstration;
    const key = attachmentKey(workspace, sessionId);
    if (
      !active
      || active.key !== key
      || active.pendingId !== entryId
      || active.screen.observationId !== observationId
      || !Number.isInteger(nodeRef)
      || !active.screen.nodes.some(node =>
        node.ref === nodeRef && node.enabled && !node.protected)
      || !isCurrentSelection(sessionId, workspace, adapter)
    ) return;
    const targetSessionId = sessionId;
    const targetWorkspace = workspace;
    const targetAdapter = adapter;
    setDemonstrating(entryId);
    setDemonstration(undefined);
    setError("");
    try {
      await targetAdapter.demonstrate(targetSessionId, observationId, nodeRef, action);
      if (
        activeSelection.current.sessionId === targetSessionId
        && activeSelection.current.workspace === targetWorkspace
        && activeSelection.current.adapter === targetAdapter
      ) {
        refreshList();
      }
    } catch (reason) {
      if (isCurrentSelection(targetSessionId, targetWorkspace, targetAdapter)) {
        setError(messageOf(reason));
      }
    } finally {
      if (isCurrentSelection(targetSessionId, targetWorkspace, targetAdapter)) {
        setDemonstration(undefined);
        setDemonstrating("");
      }
    }
  }

  if (firstRun) {
    return (
      <FirstRun
        key={workspace}
        exampleCase={firstRun}
        onOpenChat={() => setChatOpen(true)}
        onCreateWorkspace={onCreateWorkspace}
      />
    );
  }

  const activeRuns = runs.filter(run => isRunActive(run.status));
  const attention = runs.find(runNeedsAttention);
  const activeDemoKey = attachmentKey(workspace, sessionId);
  const demoDisabledReason = !online
    ? "引擎未连接"
    : sending
      ? "正在发送消息"
      : confirming
        ? "正在提交确认"
        : demonstrating
          ? "正在执行示范"
          : undefined;

  const currentStatus = progress?.status ?? "";
  const busy = ["input", "planning", "observing", "tool_call"].includes(currentStatus);
  const lastTool = entries.findLast(entry => entry.kind === "tool" && entry.status === "running");
  const activity = lastTool?.kind === "tool" ? lastTool.title : "正在选择下一步";
  async function stop() {
    if (!sessionId || stopping) return;
    setStopping(true);
    try {
      await adapter.cancel(sessionId);
      refreshList();
    } catch (reason) {
      if (isCurrentSelection(sessionId, workspace, adapter)) setError(messageOf(reason));
    } finally {
      setStopping(false);
    }
  }

  function renderEntry(entry: HomeConversationEntry) {
    if (entry.kind === "confirm" && entry.id !== progress?.pending?.id) return null;
    const active = demonstration?.key === activeDemoKey && demonstration.pendingId === entry.id
      ? demonstration : undefined;
    return (
      <ConversationEntry
        key={entry.id}
        entry={entry}
        confirming={confirming === entry.id}
        demonstration={active}
        demonstrating={demonstrating === entry.id}
        demoDisabledReason={demoDisabledReason}
        onConfirm={choose}
        onDemonstrate={demonstrate}
        onOpenRun={studio.openRun}
      />
    );
  }

  const composerBlock = (
    <div className="home-composer">
      {panel === "review" && sessionId && (
        <DraftReview workspace={workspace} sessionId={sessionId} onClose={() => setPanel(undefined)} />
      )}
      {panel === "feedback" && (
        <FeedbackPanel workspace={workspace} sessionId={sessionId || undefined}
          initialText={text} onClose={() => setPanel(undefined)} />
      )}
      {returnHash && (
        <Button size="sm" variant="ghost" icon={<ArrowLeft size={14} />}
          onClick={() => { window.location.hash = returnHash; }}>返回来源页面</Button>
      )}
      {unread && (
        <Button size="sm" variant="secondary" onClick={() => {
          followLatest.current = true;
          setUnread(false);
          if (scroller.current) scroller.current.scrollTop = scroller.current.scrollHeight;
        }}>查看新进展 ↓</Button>
      )}
      {busy && (
        <div className="home-turn-progress">
          <span role="status">{activity}</span>
          <Button size="sm" variant="secondary" disabled={stopping} onClick={() => void stop()}>
            {stopping ? "正在停止…" : "停止任务"}
          </Button>
        </div>
      )}
      <div className="home-input-dock">
        <textarea
          ref={composer}
          className="home-composer-input"
          rows={2}
          autoFocus={chatOpen}
          value={text}
          placeholder={busy ? "补充这次任务的要求…" : sessionId ? "继续追问，或交代下一项任务…" : "描述测试目标、查历史，或调整设置…"}
          onChange={event => {
            setText(event.target.value);
            sessionStorage.setItem(draftKey, event.target.value);
          }}
          onKeyDown={event => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing && !event.shiftKey && canSend) {
              event.preventDefault();
              void send();
            }
          }}
        />
        <div className="home-composer-bar">
          <div className="home-context">
            <ModelSwitcher
              sessionId={sessionId}
              mainConnectionId={mainConnectionId}
              mainConnectionLoaded={mainConnectionLoaded}
              onSelect={setMainConnectionId}
              onStatusChange={setModelSwitcherStatus}
            />
            <span className="home-context-chip">
              <Smartphone size={14} strokeWidth={1.75} aria-hidden="true" />
              <Select
                aria-label="设备"
                value={sessionId ? progress?.target?.deviceId ?? "" : deviceId}
                disabled={!online || Boolean(sessionId)}
                onChange={event => setDeviceId(event.target.value)}
              >
                <option value="">{sessionId ? "未指定设备" : "选择设备"}</option>
                {progress?.target?.deviceId && !devices.some(item => item.deviceId === progress.target?.deviceId) && (
                  <option value={progress.target.deviceId}>目标设备离线</option>
                )}
                {devices.map(item => (
                  <option key={item.deviceId} value={item.deviceId}>{deviceLabel(item)}</option>
                ))}
              </Select>
            </span>
          </div>
          <div className="home-composer-actions">
            {!sessionId && (
              <Button variant="ghost" size="sm" disabled={!online || !workspace}
                onClick={() => setPanel("feedback")}>产品需求</Button>
            )}
            <button
              type="button"
              className="home-send"
              aria-label="发送"
              disabled={!canSend}
              title={modelBlocker || (sending ? "正在发送" : "发送")}
              onClick={() => void send()}
            >
              {sending
                ? <LoaderCircle className="home-send-spinner" size={16} strokeWidth={1.75} />
                : <ArrowUp size={16} strokeWidth={2} />}
            </button>
          </div>
        </div>
      </div>
      {!online && (
        <p className="home-loop-note">Engine 未连接，恢复连接后才能在这个会话里执行。</p>
      )}
      {online && modelBlocker && (
        <p className="home-loop-note">{modelBlocker}</p>
      )}
    </div>
  );

  if (empty) {
    // 空态首页是工作室的门面:上面是能力(这个产品能干什么),中间是
    // 输入框,下面是正在进行的工作。没有营销口号,没有装饰插画——一个
    // 测试工具的首页,内容就是它能做的事和它正在做的事。
    return (
      <div className="home">
        <PageHeader
          title="首页"
          actions={
            <div className="home-header-actions">
              {exampleCase && (
                <Button
                  variant="ghost"
                  icon={<ArrowLeft size={15} />}
                  disabled={sending}
                  onClick={() => setChatOpen(false)}
                >
                  返回 Lab 示例
                </Button>
              )}
              <Badge tone={sessionReady ? "ok" : "warn"}>
                {sessionReady ? "会话已接入" : online ? "会话待接入" : "引擎未连接"}
              </Badge>
            </div>
          }
        />
        <div className="home-console">
          <div className="home-console-inner">
            <h2 className="home-hero-title">
              <span className="home-hero-title-accent">嗨，</span>今天想测点什么？
            </h2>
            <div className="home-capabilities" role="group" aria-label="能力">
              {CAPABILITIES.map(capability => (
                <button
                  key={capability.label}
                  type="button"
                  className="home-capability"
                  onClick={() => fillExample(capability.prompt)}
                >
                  <capability.icon size={15} strokeWidth={1.75} aria-hidden="true" />
                  <span>{capability.label}</span>
                </button>
              ))}
            </div>
            {composerBlock}
            {activeRuns.length > 0 && (
              <div className="home-running" aria-label="正在运行">
                {activeRuns.map(run => (
                  <button
                    key={run.runId}
                    type="button"
                    className="home-running-row"
                    onClick={() => studio.openRun(run.runId)}
                  >
                    <LoaderCircle size={14} strokeWidth={1.75} aria-hidden="true" className="home-running-icon" />
                    <span className="home-running-title">{runTitle(run)}</span>
                    <span className="home-running-meta">
                      {runStatus(run.status).label} · {run.cases.length} 条用例 · {run.devices.length} 台设备
                    </span>
                    <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" className="home-running-go" />
                  </button>
                ))}
              </div>
            )}
            {attention && (
              <div className="home-running" aria-label="最近异常">
                <button type="button" className="home-running-row" onClick={() => studio.openRun(attention.runId)}>
                  <span className="home-running-meta">最近异常</span>
                  <span className="home-running-title">{runTitle(attention)}</span>
                  <Badge tone={runStatus(attention.status).tone}>{runStatus(attention.status).label}</Badge>
                  {attention.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                  {!!attention.cleanupErrors?.length && <Badge tone="warn">清理异常</Badge>}
                  <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" className="home-running-go" />
                </button>
              </div>
            )}
            <div className="home-try" aria-label="试试这样问">
              <span className="home-try-label">试试这样问</span>
              {EXAMPLES.map(example => (
                <button type="button" key={example} className="home-try-row" onClick={() => fillExample(example)}>
                  <span>{example}</span>
                  <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" />
                </button>
              ))}
            </div>
            {error && <ConversationError message={error} />}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="home">
      <PageHeader
        title="首页"
        actions={
          <div className="home-header-actions">
            <Badge tone={sessionReady ? "ok" : "warn"}>
              {sessionReady ? "会话已接入" : online ? "会话待接入" : "引擎未连接"}
            </Badge>
          </div>
        }
      />

      <div className="home-body">
        <div className="home-chat">
        <div className="home-chat-scroll" ref={scroller} onScroll={event => {
          const pane = event.currentTarget;
          followLatest.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < 48;
          if (followLatest.current) setUnread(false);
        }}>
          {activeUsageKey && modelCalls.length > 0 && (
            <ModelUsage key={activeUsageKey} calls={modelCalls} />
          )}
          <div className="home-conversation">
            {conversationBlocks(entries).map(block => {
              if (Array.isArray(block)) {
                const reads = block.filter(item => item.method === "device.observe").length;
                return (
                  <details className="home-trace" key={block[0].id}>
                    <summary>查看执行过程 · {block.length} 次操作{reads > 0 ? `，含 ${reads} 次观察` : ""}</summary>
                    {block.map(renderEntry)}
                  </details>
                );
              }
              return renderEntry(block);
            })}
          </div>
          {error && <ConversationError message={error} />}
        </div>
        {sessionId && (
          <SessionActions workspace={workspace} calls={progress?.calls}
            onReview={() => setPanel("review")} onFeedback={() => setPanel("feedback")} />
        )}
        {composerBlock}
        </div>
      </div>
    </div>
  );
}
