import { useEffect, useRef, useState } from "react";
import {
  AppWindow,
  ArrowUp,
  ArrowUpRight,
  CircleAlert,
  LoaderCircle,
  MonitorSmartphone,
  Network,
  Smartphone,
  SquareCheckBig,
} from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { AppInventory, InstalledApp } from "../generated/protocol";
import type { RunSummary } from "../studio-state";
import { Badge, PageHeader, Select } from "../ui";
import { ConversationEntry, ConversationError } from "./home/Conversation";
import { ModelSwitcher } from "./home/ModelSwitcher";
import {
  type HomeConversationEntry,
} from "./home/session";
import {
  SESSION_STATUS_LABEL,
  relativeTime as sessionRelativeTime,
  sessionStatusTone,
  type HomeSessionsController,
} from "./home/useHomeSessions";
import "../styles/home.css";

type AppLoadState = "idle" | "loading" | "ready" | "error";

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

export function Home({ controller }: { controller: HomeSessionsController }) {
  const studio = useStudio();
  const { online, workspace, workspaces, workspaceInfo, devices, route, runs } = studio;
  const { adapter, sessions, sessionId, setSessionId, refreshList, openingId, setOpeningId } = controller;
  const [deviceId, setDeviceId] = useState(route.deviceId);
  const [appId, setAppId] = useState("");
  const [apps, setApps] = useState<InstalledApp[]>([]);
  const [appState, setAppState] = useState<AppLoadState>("idle");
  const [appError, setAppError] = useState("");
  const [appRefresh, setAppRefresh] = useState(0);
  const [text, setText] = useState("");
  const [entries, setEntries] = useState<HomeConversationEntry[]>([]);
  const [sending, setSending] = useState(false);
  const [confirming, setConfirming] = useState("");
  const [error, setError] = useState("");
  const composer = useRef<HTMLTextAreaElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const dispose = useRef<() => void>(() => {});

  const device = devices.find(item => item.deviceId === deviceId);
  const preferredApp = device ? workspaceInfo?.apps?.[device.platform] ?? "" : "";
  const canSend = adapter.available && online && Boolean(workspace) && Boolean(text.trim()) && !sending;

  useEffect(() => {
    if (route.deviceId) setDeviceId(route.deviceId);
  }, [route.deviceId]);

  useEffect(() => {
    if (deviceId && !devices.some(item => item.deviceId === deviceId)) setDeviceId("");
  }, [devices, deviceId]);

  useEffect(() => {
    setApps([]);
    setAppId("");
    setAppError("");
    setAppState("idle");
    if (!online || !workspace || !deviceId) return;
    let active = true;
    setAppState("loading");
    void call("app.list", workspace, { deviceId }).then((value: AppInventory) => {
      if (!active) return;
      setApps(value.apps);
      setAppState("ready");
      if (preferredApp) setAppId(current => current || preferredApp);
    }).catch((reason: unknown) => {
      if (!active) return;
      setAppError(messageOf(reason));
      setAppState("error");
    });
    return () => { active = false; };
  }, [online, workspace, deviceId, preferredApp, appRefresh]);

  useEffect(() => {
    const element = scroller.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [entries, error]);

  useEffect(() => () => dispose.current(), []);

  function subscribeTo(id: string) {
    dispose.current = adapter.subscribe(
      id,
      entry => setEntries(current => {
        // Tool cards change state as the loop advances (running -> done);
        // the adapter republishes them under the same id, so merge by id
        // instead of blindly appending. Order is stable: a replaced entry
        // keeps its original position in the conversation.
        const index = current.findIndex(existing => existing.id === entry.id);
        if (index < 0) return [...current, entry];
        const next = [...current];
        next[index] = entry;
        return next;
      }),
      message => setError(message),
    );
  }

  // The sidebar drives sessionId: picking a history session sets it to the
  // engine id, starting a new one clears it. Home reacts to that single source
  // of truth — attaching and subscribing when an id appears, resetting the
  // conversation when it is cleared. A freshly created session uses a lazy
  // local key (not yet an engine id), so attach is a no-op the adapter absorbs.
  const attachedRef = useRef("");
  useEffect(() => {
    if (!sessionId) {
      dispose.current();
      dispose.current = () => {};
      attachedRef.current = "";
      setEntries([]);
      setError("");
      return;
    }
    if (attachedRef.current === sessionId) return;
    if (!adapter.available || !workspace) return;
    let cancelled = false;
    setOpeningId(sessionId);
    setError("");
    void adapter.attach(sessionId, workspace)
      .then(() => {
        if (cancelled) return;
        attachedRef.current = sessionId;
        dispose.current();
        setEntries([]);
        subscribeTo(sessionId);
      })
      .catch(reason => {
        if (!cancelled) setError(messageOf(reason));
      })
      .finally(() => {
        if (!cancelled) setOpeningId("");
      });
    return () => { cancelled = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, adapter, workspace]);

  function fillExample(value: string) {
    setText(value);
    composer.current?.focus();
  }

  async function send() {
    const value = text.trim();
    if (!adapter.available || !value || !workspace || sending) return;
    setSending(true);
    setError("");
    try {
      let id = sessionId;
      if (!id) {
        const created = await adapter.create({
          workspaceId: workspace,
          ...(deviceId ? { deviceId } : {}),
          ...(appId ? { appId } : {}),
        });
        id = created.sessionId;
        attachedRef.current = id;
        setSessionId(id);
        subscribeTo(id);
      }
      setEntries(current => [...current, {
        kind: "text",
        id: crypto.randomUUID(),
        role: "user",
        text: value,
      }]);
      setText("");
      await adapter.send(id, value);
      // The send bumps updatedAt and may seed the title, so refresh the list
      // once the loop has had a moment to persist the turn.
      refreshList();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSending(false);
    }
  }

  async function choose(entryId: string, optionId: string) {
    if (!adapter.available || !sessionId || confirming) return;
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

  const appOptions = apps.slice();
  if (appId && !appOptions.some(app => app.appId === appId)) {
    appOptions.unshift({ appId, name: appId });
  }

  const empty = entries.length === 0;

  // 首页的动态就是工作本身:需要介入的(待确认、正在跑)置顶,安静的
  // 历史跟在下面。运行另有运行页,这里只在有正在跑的运行时带一行。
  const activeRuns = runs.filter(item => item.status === "running" || item.status === "queued");
  const attentionSessions = sessions.filter(item => item.pending || sessionStatusTone(item) === "active");
  const restingSessions = sessions
    .filter(item => !item.pending && sessionStatusTone(item) !== "active")
    .slice(0, 4);
  const hasWork = attentionSessions.length + activeRuns.length + restingSessions.length > 0;

  const composerBlock = (
    <div className="home-composer">
      <div className="home-input-dock">
        <textarea
          ref={composer}
          className="home-composer-input"
          rows={2}
          value={text}
          placeholder="描述要在设备上验证的事"
          onChange={event => setText(event.target.value)}
          onKeyDown={event => {
            if (event.key === "Enter" && !event.shiftKey && canSend) {
              event.preventDefault();
              void send();
            }
          }}
        />
        <div className="home-composer-bar">
          <div className="home-context">
            <ModelSwitcher />
            <span className="home-context-chip">
              <Smartphone size={14} strokeWidth={1.75} aria-hidden="true" />
              <Select
                aria-label="设备"
                value={deviceId}
                disabled={!online}
                onChange={event => setDeviceId(event.target.value)}
              >
                <option value="">选择设备</option>
                {devices.map(item => (
                  <option key={item.deviceId} value={item.deviceId}>{deviceLabel(item)}</option>
                ))}
              </Select>
            </span>
            <span className="home-context-chip">
              <AppWindow size={14} strokeWidth={1.75} aria-hidden="true" />
              <Select
                aria-label="App"
                value={appId}
                disabled={!deviceId || appState === "loading"}
                onChange={event => setAppId(event.target.value)}
              >
                <option value="">{appState === "loading" ? "读取 App…" : "自动识别 App"}</option>
                {appOptions.map(item => (
                  <option key={item.appId} value={item.appId}>{item.name ?? item.appId}</option>
                ))}
              </Select>
            </span>
            {appError && (
              <button
                type="button"
                className="home-context-error"
                onClick={() => setAppRefresh(value => value + 1)}
                title={appError}
              >
                App 读取失败，重试
              </button>
            )}
          </div>
          <div className="home-composer-actions">
            <span className="home-enter-hint">Enter 发送</span>
            <button
              type="button"
              className="home-send"
              aria-label="发送"
              disabled={!canSend}
              title="发送"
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
    </div>
  );

  function openSession(id: string) {
    if (openingId) return;
    setOpeningId(id);
    controller.setSessionId(id);
  }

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
              <Badge tone={adapter.available ? "ok" : "warn"}>
                {adapter.available ? "会话已接入" : "会话待接入"}
              </Badge>
            </div>
          }
        />
        <div className={"home-console" + (hasWork ? "" : " home-console--calm")}>
          <div className="home-console-inner">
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
            {hasWork ? (
              <section className="home-section home-section--activity" aria-label="工作进行时">
                <div className="home-activity-list">
                  {attentionSessions.map(session => {
                    const tone = sessionStatusTone(session);
                    return (
                      <button
                        key={session.id}
                        type="button"
                        className={"home-activity-row" + (session.pending ? " home-activity-row--attention" : "")}
                        onClick={() => openSession(session.id)}
                      >
                        {session.pending
                          ? <CircleAlert size={15} strokeWidth={1.75} aria-hidden="true" className="home-activity-icon home-activity-icon--warn" />
                          : <LoaderCircle size={15} strokeWidth={1.75} aria-hidden="true" className="home-activity-icon home-activity-icon--spin" />}
                        <span className="home-activity-title">{session.title}</span>
                        <span className="home-activity-meta">
                          {session.pending ? "待确认" : SESSION_STATUS_LABEL[tone]} · {sessionRelativeTime(session.updatedAt)}
                        </span>
                      </button>
                    );
                  })}
                  {activeRuns.map(run => (
                    <button
                      key={run.runId}
                      type="button"
                      className="home-activity-row"
                      onClick={() => studio.openRun(run.runId)}
                    >
                      <LoaderCircle size={15} strokeWidth={1.75} aria-hidden="true" className="home-activity-icon home-activity-icon--spin" />
                      <span className="home-activity-title">{runTitle(run)}</span>
                      <span className="home-activity-meta">
                        运行中 · {run.cases.length} 条用例 · {run.devices.length} 台设备
                      </span>
                    </button>
                  ))}
                  {restingSessions.map(session => (
                    <button
                      key={session.id}
                      type="button"
                      className="home-activity-row home-activity-row--quiet"
                      onClick={() => openSession(session.id)}
                    >
                      <span
                        className={"home-activity-dot home-activity-dot--" + sessionStatusTone(session)}
                        aria-hidden="true"
                      />
                      <span className="home-activity-title">{session.title}</span>
                      <span className={"home-activity-meta" + (sessionStatusTone(session) === "failed" ? " home-activity-meta--err" : "")}>
                        {SESSION_STATUS_LABEL[sessionStatusTone(session)]} · {sessionRelativeTime(session.updatedAt)}
                      </span>
                    </button>
                  ))}
                </div>
              </section>
            ) : (
              <div className="home-try" aria-label="试试这样问">
                <span className="home-try-label">试试这样问</span>
                {EXAMPLES.map(example => (
                  <button type="button" key={example} className="home-try-row" onClick={() => fillExample(example)}>
                    <span>{example}</span>
                    <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" />
                  </button>
                ))}
              </div>
            )}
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
            <Badge tone={adapter.available ? "ok" : "warn"}>
              {adapter.available ? "会话已接入" : "会话待接入"}
            </Badge>
          </div>
        }
      />

      <div className="home-body">
        <div className="home-chat">
        <div className="home-chat-scroll" ref={scroller}>
          <div className="home-conversation">
            {entries.map(entry => (
              <ConversationEntry
                key={entry.id}
                entry={entry}
                confirming={confirming === entry.id}
                onConfirm={choose}
                onOpenRun={studio.openRun}
              />
            ))}
          </div>
          {error && <ConversationError message={error} />}
        </div>
        {composerBlock}
        </div>
      </div>
    </div>
  );
}
