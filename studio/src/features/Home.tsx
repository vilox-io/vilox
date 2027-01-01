import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  AppWindow,
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  FileText,
  LoaderCircle,
  MonitorSmartphone,
  Network,
  Play,
  Plus,
  Settings2,
  Smartphone,
  SquareCheckBig,
} from "lucide-react";
import { isRunActive, runNeedsAttention } from "../run-submission";
import { useStudio } from "../StudioContext";
import { deviceStatus, platformLabel } from "../device-display";
import { loadView } from "../ui/loadView";
import { runStatus, type DeviceView, type RunSummary, type WorkspaceView } from "../studio-state";
import { Badge, Button, PageHeader, Select, toast } from "../ui";
import { ConversationEntry, ConversationError, type LocalInputControls } from "./home/Conversation";
import { PluginActions } from "./plugins/PluginActions";
import type { AgentSession } from "./home/agentAdapter";
import { SessionActions } from "./home/SessionActions";
import { FirstRun } from "./home/FirstRun";
import { ModelSwitcher, type ModelSwitcherStatus } from "./home/ModelSwitcher";
import { ModelUsage } from "./home/ModelUsage";
import {
  canDemonstrateNode,
  canLocalInputNode,
  sessionIsRunning,
  type HomeSessionContext,
  type HomeSessionIntent,
  type HomeConversationEntry,
  type HomeDemonstrateAction,
  type HomeDemonstration,
  type HomeModelCall,
} from "./home/session";
import type { HomeSessionsController } from "./home/useHomeSessions";
import "../styles/home.css";
import "./home/ai-conversation.css";
import "./home/app-home.css";

const RunLauncher = loadView(() => import("./RunLauncher").then(m => m.RunLauncher));
const DraftReview = loadView(() => import("./home/DraftReview").then(m => m.DraftReview));

const CAPABILITIES = [
  { icon: SquareCheckBig, label: "验证功能", intent: "explore", prompt: "验证登录页验证码错误提示" },
  { icon: MonitorSmartphone, label: "跑一遍冒烟", intent: "task", prompt: "在这台设备上跑一遍首页冒烟" },
  { icon: Network, label: "抓包生成 Mock", intent: "task", prompt: "抓一次下单请求,生成 Mock" },
] as const;

const EXAMPLES = [
  "验证登录表单的昵称回显",
  "暂停页价格为 0 时购买按钮应隐藏",
  "连点三次收藏按钮,状态不应错乱",
  "抓一遍首页 Feed 的完整链路,把 499 的接口 Mock 成 200",
];

function deviceLabel(device: DeviceView) {
  return `${device.name} · ${platformLabel(device.platform)} · ${deviceStatus(device).label}`;
}

function runTitle(run: RunSummary) {
  const first = run.caseTitles?.[0] ?? run.cases[0] ?? run.kind;
  const extra = run.cases.length > 1 ? ` 等 ${run.cases.length} 条` : "";
  return first + extra;
}

function workspaceApps(info: WorkspaceView | undefined, workspaceId: string) {
  if (!info) return [];
  const apps: WorkspaceView[] = [];
  const appId = info.appId?.trim() ?? "";
  const primaryApps = info.apps ?? {};
  if (appId || Object.values(primaryApps).some(value => Boolean(value?.trim()))) {
    apps.push({ ...info, workspaceId, appId, apps: primaryApps });
  }
  for (const app of info.applications ?? []) {
    apps.push({
      ...info,
      workspaceId,
      appId: app.id.trim(),
      name: app.name,
      apps: app.targets ?? {},
      exampleCase: undefined,
    });
  }
  return apps;
}

function appPlatforms(app: WorkspaceView) {
  const labels = new Set<string>();
  for (const [key, value] of Object.entries(app.apps ?? {})) {
    if (!value.trim()) continue;
    const platform = key.split(":")[0];
    if (platform === "android" || platform === "ios" || platform === "harmony") {
      labels.add(platformLabel(platform));
    }
  }
  return [...labels];
}

function appPackageNames(app: WorkspaceView) {
  return [...new Set(
    Object.entries(app.apps ?? {})
      .filter(([key, value]) => {
        const platform = key.split(":")[0];
        return (platform === "android" || platform === "ios" || platform === "harmony")
          && Boolean(value.trim());
      })
      .map(([, value]) => value.trim()),
  )];
}

function appMatchTokens(app: WorkspaceView, text: string) {
  const normalized = text.normalize("NFKC").toLowerCase();
  const matched = new Set<string>();
  for (const value of [app.appId ?? "", app.name, ...Object.values(app.apps ?? {})]) {
    const token = value.trim().normalize("NFKC").toLowerCase();
    if (!token) continue;
    let at = normalized.indexOf(token);
    while (at >= 0) {
      const before = normalized[at - 1] ?? "";
      const after = normalized[at + token.length] ?? "";
      if (!/[a-z0-9_.-]/.test(before) && !/[a-z0-9_.-]/.test(after)) {
        matched.add(token);
        break;
      }
      at = normalized.indexOf(token, at + 1);
    }
  }
  return matched;
}

function appMatchesText(app: WorkspaceView, text: string) {
  return appMatchTokens(app, text).size > 0;
}

function appMetaLabel(app: WorkspaceView, includePackages = false) {
  const parts: string[] = [];
  const platforms = appPlatforms(app);
  if (platforms.length) parts.push(platforms.join(" · "));
  else parts.push("尚未配置平台");
  if (includePackages) {
    const packages = appPackageNames(app).slice(0, 2);
    if (packages.length) parts.push(packages.join(" · "));
    else if (app.appId?.trim()) parts.push(app.appId.trim());
  }
  return parts.join(" · ");
}

function duplicateAppNames(workspaces: WorkspaceView[]) {
  const counts = new Map<string, number>();
  for (const app of workspaces) {
    const name = app.name.trim();
    counts.set(name, (counts.get(name) ?? 0) + 1);
  }
  return new Set([...counts].filter(([, count]) => count > 1).map(([name]) => name));
}

function findSampleApp(apps: WorkspaceView[]) {
  return apps.find(app =>
    Boolean(app.exampleCase) && app.name.trim().toLowerCase() === "lab")
    ?? apps.find(app => Boolean(app.exampleCase));
}

function preferredAppFor(app: WorkspaceView | undefined, device: DeviceView | undefined) {
  if (!app) return "";
  if (device) {
    const exact = app.apps?.[`${device.platform}:${device.kind}`]?.trim();
    if (exact) return exact;
    return app.apps?.[device.platform]?.trim() ?? "";
  }
  const packages = appPackageNames(app);
  return packages.length === 1 ? packages[0] : "";
}

function deviceKindLabel(kind: string) {
  if (kind === "physical") return "真机";
  if (kind === "simulator") return "模拟器";
  return "";
}

function sessionIntent(text: string): HomeSessionIntent {
  const shortcut = CAPABILITIES.find(item => item.prompt === text);
  if (shortcut) return shortcut.intent;
  if (!requiresAppTarget(text)) return "library";
  // These actions need planning tools even with a fully specified device.
  const task = /抓包|抓取|抓一次|抓一遍|mock|冒烟|跑一遍|运行用例|执行用例|重跑|录制|安装|卸载|新建用例|保存用例|修改用例|删除用例|\b(?:capture|run|rerun|install|uninstall|record)\b/i;
  return task.test(text.normalize("NFKC")) ? "task" : "explore";
}

function requiresAppTarget(text: string) {
  const normalized = text.normalize("NFKC").toLowerCase().trim();
  if (!normalized) return false;
  const queryLike = /(哪些|哪个|是什么|为什么|怎么|如何|多少|几个|有没有|是否|列出|查看|看看|查询|搜索|查找|汇总|统计|历史|最近|昨天|今天|原因|日志)|\b(?:what|which|why|how|when|where|list|show|search|find|summari[sz]e|history|recent|yesterday|today)\b|[？?]|(?:吗|呢)\s*$/i;
  const directAction = /(测试一下|测一下|测下|跑(?:一遍|一下|一次|个|测试|用例|冒烟)|再跑|重跑|复现|点击|点一下|连点|长按|输入|滑动|抓一次|抓一遍|抓取|录制|安装|卸载|删除|保存|新建|创建|修改|改成|改一下|设为|设置成|切换到|重试|生成\s*mock|创建\s*mock|配置\s*mock|(?:运行|执行)(?:一下|一遍|一次|冒烟|用例|测试))/i;
  const imperativeAction = /^(?:请|帮我|帮忙|麻烦|给我|直接)?\s*(?:验证(?!码|记录|结果|报告|历史)|测试(?!用例|结果|报告|记录|历史)|抓包(?!记录|结果|历史|日志|数据|列表|详情|文件|情况)|打开(?!失败|不了|后|时|记录|日志|原因))/i;
  const action = /(验证(?!码|记录|结果|报告|历史)|测试(?!用例|结果|报告|记录|历史)|启动|打开|抓包|应隐藏|应该|不应|显示为|等于|包含|回显|校验|断言|生成\s*mock|创建\s*mock|配置\s*mock|mock\s*(?:成|为))/i;
  const followUpAction = /(?:然后|接着|并且|并|再|顺便|随后)\s*(?:测试|跑|运行|执行|重跑|点击|打开|启动|抓|录制|安装|卸载|删除|保存|新建|创建|修改|设|复现|验证(?!码))|\b(?:then|and then|next)\s+(?:test|run|execute|rerun|tap|click|open|launch|capture|record|install|uninstall|delete|save|create|modify|reproduce|verify)\b/i;
  const historicalText = normalized
    .replace(
      /((?:最近|刚刚|已经|已|曾|曾经|今天|昨天|前天|上次|之前|此前)\s*)(?:重跑|运行|执行|创建|修改|保存|安装|删除|录制|生成|更新|提交|测试|抓包|验证|点击|操作)(?=(?:过|了|的|用例|运行|记录|结果|文件|应用|规则|任务|mock|日志|报告|失败|成功|完成|情况|数据|接口))/gi,
      "$1",
    )
    .replace(/(?:重跑|运行|执行|创建|修改|保存|安装|删除|录制|生成|更新|提交|测试|抓包|点击|验证)过/gi, "已完成");
  if (followUpAction.test(historicalText)) return true;
  if (directAction.test(historicalText)) return true;
  if (imperativeAction.test(historicalText)) return true;
  if (queryLike.test(historicalText)) return false;
  if (action.test(historicalText)) return true;
  return /\b(?:verify|reproduce|rerun|relaunch|tap|click|long-?press|swipe|install|uninstall|delete|save|open|launch|change|set|configure|capture)\b|\b(?:run|execute|test|launch|start|open)\s+(?:the\s+)?(?:app|test|tests|case|cases|suite|smoke|flow)\b|\btype\s+into\b|\bmock\s+(?:the\s+)?(?:response|api|endpoint)\b/i.test(historicalText);
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function localInputErrorForCode(code?: string) {
  if (code === "AGENT_LOCAL_INPUT_INTERRUPTED") {
    return "会话收到新指示，未执行本次输入，请按最新画面重新输入";
  }
  if (code === "AGENT_LIVE_OBSERVATION_REQUIRED" || code === "AGENT_LOCAL_INPUT_SCREEN_CHANGED") {
    return "画面已变化，请在最新画面重新选择输入字段";
  }
  if (code === "AGENT_LOCAL_INPUT_TARGET_CHANGED") {
    return "本次输入请求已过期或目标字段已变化，请重新观察后再输入";
  }
  return undefined;
}

function localInputErrorCode(reason: unknown) {
  if (reason && typeof reason === "object" && "code" in reason) {
    const code = (reason as { code?: unknown }).code;
    if (typeof code === "string" && code) return code;
  }
  return messageOf(reason);
}

function localInputErrorMessage(reason: unknown) {
  return localInputErrorForCode(localInputErrorCode(reason)) ?? messageOf(reason);
}

function attachmentKey(workspaceId: string, sessionId: string) {
  return `${workspaceId}\u0000${sessionId}`;
}

function appendDraft(existing: string, incoming: string) {
  if (!existing) return incoming;
  if (!incoming) return existing;
  return existing.endsWith("\n") ? existing + incoming : `${existing}\n${incoming}`;
}

function mainModelBlocker({
  online,
  workspace,
  sessionId,
  mainConnectionLoaded,
  mainConnectionId,
  status,
}: {
  online: boolean;
  workspace: string;
  sessionId: string;
  mainConnectionLoaded: boolean;
  mainConnectionId: string;
  status?: ModelSwitcherStatus;
}) {
  if (!online) return "";
  if (!workspace) return "请先选择工作区。";
  if (sessionId && !mainConnectionLoaded) return "正在读取本次会话主模型…";
  if (!status || status.loadState === "idle" || status.loadState === "loading") {
    return "正在读取模型配置，暂时不能发送。";
  }
  if (status.loadState === "error") return "模型配置读取失败，请前往设置检查。";
  const effectiveId = mainConnectionId || status.defaultConnectionId;
  if (!effectiveId) {
    return sessionId
      ? "当前工作区尚未配置可用的主模型，请前往设置。"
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

interface PendingStart extends HomeSessionContext {
  token: number;
  text: string;
  appName?: string;
}

interface PendingAsk {
  id: number;
  workspaceId: string;
  text: string;
}

interface StartAppResolution {
  app?: WorkspaceView;
  external?: WorkspaceView[];
  localMentioned?: boolean;
}

export function Home({ controller, onCreateWorkspace }: HomeProps) {
  const studio = useStudio();
  const { online, workspace, workspaceInfo, devices, route, allRuns } = studio;
  const {
    adapter,
    sessionId,
    sessionWorkspaceId,
    setSessionId,
    listState,
    mainConnectionId,
    mainConnectionLoaded,
    setMainConnectionId,
    setSessionMainConnection,
    refreshList,
    setOpeningId,
  } = controller;
  const selectedWorkspace = sessionId ? (sessionWorkspaceId || workspace) : workspace;
  const selectedWorkspaceInfo = selectedWorkspace === workspace
    ? workspaceInfo
    : studio.workspaces.find(item => item.workspaceId === selectedWorkspace);
  const agentDisabled = selectedWorkspaceInfo?.agentDisabled === true;
  const [chatOpen, setChatOpen] = useState(false);
  const [deviceId, setDeviceId] = useState(route.deviceId);
  const [launchDevice, setLaunchDevice] = useState<string>();
  const [text, setText] = useState("");
  const [choice, setChoice] = useState<{ text: string; intent: "explore" | "task" }>();
  const [pendingStart, setPendingStart] = useState<PendingStart>();
  const [guideOpen, setGuideOpen] = useState(() => Boolean(workspaceInfo?.exampleCase));
  const [reviewOpen, setReviewOpen] = useState(false);
  const [returnHash, setReturnHash] = useState("");
  const [pendingAsk, setPendingAsk] = useState<PendingAsk>();
  const [checkedAskId, setCheckedAskId] = useState(0);
  const draftKey = `vilox:composer:${selectedWorkspace}:${sessionId}`;
  const pendingStartRef = useRef<PendingStart | undefined>(undefined);
  const pendingAskSequence = useRef(0);
  const appliedAsk = useRef<{ id: number; key: string; base: string; value: string } | undefined>(undefined);
  const initializedWorkspace = useRef("");
  const pendingToken = useRef(0);
  const pendingSend = useRef(0);
  const pendingAskId = pendingAsk && pendingAsk.workspaceId === selectedWorkspace && pendingAsk.id > 0
    ? pendingAsk.id
    : 0;
  const pendingAskActive = pendingAskId > 0;
  const pendingAskWaiting = pendingAskActive
    && !sessionId
    && listState !== "error"
    && checkedAskId !== pendingAskId;

  useLayoutEffect(() => {
    setReviewOpen(false);
  }, [selectedWorkspace, sessionId]);

  useLayoutEffect(() => {
    if (initializedWorkspace.current === workspace) return;
    initializedWorkspace.current = workspace;
    setReturnHash("");
    setPendingAsk(undefined);
    if (!workspace) return;
    const key = `vilox:ask:${workspace}`;
    const raw = sessionStorage.getItem(key);
    if (!raw) return;
    let incoming: { text?: unknown; returnHash?: unknown } | null;
    try {
      incoming = JSON.parse(raw);
    } catch {
      sessionStorage.removeItem(key);
      toast("无法读取跨页提问，请从原页面重新选择。", "err");
      return;
    }
    if (typeof incoming?.returnHash === "string" && incoming.returnHash.startsWith("#/")) {
      setReturnHash(incoming.returnHash);
    }
    if (agentDisabled || typeof incoming?.text !== "string" || !incoming.text) {
      sessionStorage.removeItem(key);
      return;
    }
    setPendingAsk({
      id: ++pendingAskSequence.current,
      workspaceId: workspace,
      text: incoming.text,
    });
    setChatOpen(true);
  }, [workspace]);

  useLayoutEffect(() => {
    if (!selectedWorkspace) return;
    const stored = sessionStorage.getItem(draftKey) ?? "";
    if (pendingAskActive) {
      if (agentDisabled) return;
      if (pendingAskWaiting && pendingAsk) {
        setText(appendDraft(stored, pendingAsk.text));
        setChatOpen(true);
      }
      return;
    }
    setText(stored);
    if (stored) setChatOpen(true);
  }, [draftKey, pendingAsk, pendingAskActive, pendingAskWaiting, selectedWorkspace]);

  useLayoutEffect(() => {
    if (agentDisabled || !pendingAsk || !pendingAskActive || pendingAskWaiting) return;
    const stored = sessionStorage.getItem(draftKey) ?? "";
    const applied = appliedAsk.current;
    let next = stored;
    if (applied?.id === pendingAsk.id) {
      if (applied.key === draftKey) {
        appliedAsk.current = { id: pendingAsk.id, key: draftKey, base: stored, value: stored };
      } else {
        if (
          applied.base !== applied.value
          && sessionStorage.getItem(applied.key) === applied.value
        ) {
          if (applied.base) sessionStorage.setItem(applied.key, applied.base);
          else sessionStorage.removeItem(applied.key);
        }
        next = appendDraft(stored, pendingAsk.text);
        sessionStorage.setItem(draftKey, next);
        appliedAsk.current = { id: pendingAsk.id, key: draftKey, base: stored, value: next };
      }
    } else {
      next = appendDraft(stored, pendingAsk.text);
      sessionStorage.setItem(draftKey, next);
      appliedAsk.current = { id: pendingAsk.id, key: draftKey, base: stored, value: next };
    }
    sessionStorage.removeItem(`vilox:ask:${pendingAsk.workspaceId}`);
    setText(next);
    setChatOpen(true);
    setPendingAsk(current => current?.id === pendingAsk.id ? undefined : current);
  }, [draftKey, pendingAsk, pendingAskActive, pendingAskWaiting]);

  useEffect(() => {
    if (agentDisabled || !pendingAskActive || pendingAskId <= 0 || sessionId || checkedAskId === pendingAskId) return;
    if (!online || listState !== "ready") return;
    setCheckedAskId(pendingAskId);
  }, [agentDisabled, checkedAskId, pendingAskActive, pendingAskId, sessionId, online, listState]);

  useLayoutEffect(() => {
    const pending = pendingStartRef.current;
    if (!sessionId && pending && pending.workspaceId === selectedWorkspace) {
      setChatOpen(true);
    }
  }, [selectedWorkspace, sessionId]);
  const [entries, setEntries] = useState<HomeConversationEntry[]>([]);
  const [sending, setSending] = useState(false);
  const [snapshot, setSnapshot] = useState<{ key: string; session: AgentSession }>();
  const progress = snapshot?.key === attachmentKey(selectedWorkspace, sessionId) ? snapshot.session : undefined;
  const [stopping, setStopping] = useState(false);
  const followLatest = useRef(true);
  const [unread, setUnread] = useState(false);
  const [confirming, setConfirming] = useState("");
  const [demonstrating, setDemonstrating] = useState("");
  const [demonstration, setDemonstration] = useState<ActiveDemonstration>();
  const [localInputText, setLocalInputText] = useState("");
  const [localInputReplace, setLocalInputReplace] = useState(true);
  const [localInputTarget, setLocalInputTarget] = useState<{ observationId: string; nodeRef: number }>();
  const [localInputSubmitting, setLocalInputSubmitting] = useState("");
  const [modelCallState, setModelCallState] = useState<{ key: string; calls: HomeModelCall[] }>({
    key: "",
    calls: [],
  });
  const [error, setError] = useState("");
  const [modelSwitcherStatus, setModelSwitcherStatus] = useState<ModelSwitcherStatus>();
  const composer = useRef<HTMLTextAreaElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  // Subscription callbacks can outlive the render that started them. Check
  // the committed selection before touching the visible conversation.
  const activeSelection = useRef({ sessionId, workspace: selectedWorkspace, adapter });
  const localInputPending = useRef<{
    key: string;
    pendingId: string;
    callIds: Set<string>;
  } | undefined>(undefined);
  const activeUsageKey = selectedWorkspace && sessionId ? attachmentKey(selectedWorkspace, sessionId) : "";
  const modelCalls = activeUsageKey && modelCallState.key === activeUsageKey
    ? modelCallState.calls
    : [];
  const demonstrationIdentity = demonstration
    ? `${demonstration.key}\u0000${demonstration.pendingId}\u0000${demonstration.screen.observationId}`
    : "";

  const effectiveLocalInputTarget = demonstration?.key === activeUsageKey
    ? demonstration.localInputTarget ?? localInputTarget
    : undefined;

  useLayoutEffect(() => {
    activeSelection.current = { sessionId, workspace: selectedWorkspace, adapter };
    return () => { activeSelection.current.workspace = ""; };
  }, [sessionId, selectedWorkspace, adapter]);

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

  function clearLocalInputDraft() {
    setLocalInputText("");
    setLocalInputTarget(undefined);
    setLocalInputReplace(true);
  }

  function selectLocalInputNode(observationId: string, nodeRef: number) {
    if (
      agentDisabled
      || !online
      || !selectedWorkspace
      || !sessionId
      || sending
      || confirming
      || demonstrating
      || localInputSubmitting
    ) return;
    const active = demonstration;
    const key = attachmentKey(selectedWorkspace, sessionId);
    if (
      !active
      || active.key !== key
      || active.screen.observationId !== observationId
      || !Number.isInteger(nodeRef)
      || nodeRef < 1
    ) return;
    const node = active.screen.nodes.find(item => item.ref === nodeRef);
    if (!node || !canLocalInputNode(node)) return;
    const pinned = active.localInputTarget;
    if (pinned && (pinned.nodeRef !== nodeRef || pinned.observationId !== observationId)) return;
    if (localInputTarget?.observationId === observationId && localInputTarget.nodeRef === nodeRef) return;
    setLocalInputTarget({ observationId, nodeRef });
    setLocalInputText("");
    setLocalInputReplace(true);
    setError("");
  }

  const apps = workspaceApps(workspaceInfo, workspace);
  const duplicateNames = duplicateAppNames(apps);
  const exampleCase = workspaceInfo?.exampleCase;
  const sampleApp = findSampleApp(apps) ?? (exampleCase ? workspaceInfo : undefined);
  const selectedApps = workspaceApps(selectedWorkspaceInfo, selectedWorkspace);
  const targetAppId = typeof progress?.target?.appId === "string" ? progress.target.appId.trim() : "";
  const targetPackage = typeof progress?.target?.app === "string" ? progress.target.app.trim() : "";
  const targetApp = (targetAppId
    ? selectedApps.find(app => app.appId?.trim() === targetAppId)
    : undefined) ?? (targetPackage
    ? selectedApps.find(app => appPackageNames(app).includes(targetPackage))
    : undefined);
  const targetAppName = targetApp?.name.trim() || targetAppId || targetPackage;
  const modelStatus = modelSwitcherStatus?.workspace === selectedWorkspace
    ? modelSwitcherStatus
    : undefined;
  const modelBlocker = mainModelBlocker({
    online,
    workspace: selectedWorkspace,
    sessionId,
    mainConnectionLoaded,
    mainConnectionId,
    status: modelStatus,
  });
  const empty = entries.length === 0;
  const showChat = Boolean(sessionId)
    || (!agentDisabled && (!empty || Boolean(pendingStart) || pendingAskActive));
  const showFirstRun = guideOpen
    && Boolean(exampleCase)
    && !sessionId
    && !pendingStart
    && !choice
    && !chatOpen
    && empty;
  const canSend = online
    && Boolean(selectedWorkspace)
    && Boolean(text.trim())
    && !sending
    && !confirming
    && !demonstrating
    && !localInputSubmitting
    && !pendingStart
    && !pendingAskWaiting
    && !agentDisabled
    && !modelBlocker;

  useEffect(() => {
    setDemonstration(undefined);
    setDemonstrating("");
    setLocalInputText("");
    setLocalInputTarget(undefined);
    setLocalInputReplace(true);
    setLocalInputSubmitting("");
    localInputPending.current = undefined;
    if (pendingStartRef.current && pendingStartRef.current.workspaceId !== selectedWorkspace) {
      const pending = pendingStartRef.current;
      sessionStorage.setItem(`vilox:composer:${pending.workspaceId}:`, pending.text);
      updatePendingStart(undefined);
      setChoice(undefined);
      setGuideOpen(false);
    }
    if (sessionId) {
      if (pendingStartRef.current) updatePendingStart(undefined);
      setChoice(undefined);
      setGuideOpen(false);
    }
  }, [selectedWorkspace, sessionId]);

  useEffect(() => {
    if (!agentDisabled || !pendingAsk) return;
    sessionStorage.removeItem(`vilox:ask:${pendingAsk.workspaceId}`);
    setPendingAsk(undefined);
  }, [agentDisabled, pendingAsk]);

  useEffect(() => {
    if (!agentDisabled) return;
    setChoice(undefined);
    setReviewOpen(false);
    setDemonstrating("");
    setDemonstration(undefined);
    setLocalInputSubmitting("");
    clearLocalInputDraft();
    localInputPending.current = undefined;
    const pending = pendingStartRef.current;
    if (!pending) return;
    updatePendingStart(undefined);
    if (pending.workspaceId !== selectedWorkspace) return;
    const stored = sessionStorage.getItem(draftKey) ?? "";
    if (!stored.trim()) sessionStorage.setItem(draftKey, pending.text);
    setText(current => current.trim() ? current : pending.text);
  }, [agentDisabled, draftKey, selectedWorkspace]);

  useEffect(() => {
    setLocalInputText("");
    setLocalInputTarget(undefined);
    setLocalInputReplace(true);
  }, [demonstrationIdentity]);

  useEffect(() => {
    if (route.deviceId) setDeviceId(route.deviceId);
  }, [route.deviceId]);

  useEffect(() => {
    const element = scroller.current;
    if (!element) return;
    if (followLatest.current) element.scrollTop = element.scrollHeight;
    else setUnread(true);
  }, [entries, error]);

  function updatePendingStart(next?: PendingStart) {
    pendingStartRef.current = next;
    setPendingStart(next);
  }

  useEffect(() => {
    if (!pendingStart || pendingStart.workspaceId !== selectedWorkspace || sessionId) return;
    if (!online || sending || modelBlocker || agentDisabled) return;
    void sendPendingStart(pendingStart);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pendingStart, selectedWorkspace, online, adapter, sending, sessionId, modelBlocker, agentDisabled]);

  function subscribeTo(
    id: string,
    targetAdapter = adapter,
    targetWorkspace = selectedWorkspace,
  ) {
    return targetAdapter.subscribe(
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
        const pendingLocalInput = localInputPending.current;
        if (pendingLocalInput?.key === key) {
          const stillInitialPause = session.status === "waiting_user"
            && session.pending?.id === pendingLocalInput.pendingId;
          if (!stillInitialPause) {
            const newCalls = (session.calls ?? []).filter(call =>
              typeof call.id === "string"
              && call.id !== ""
              && !pendingLocalInput.callIds.has(call.id));
            const localCallIndex = newCalls.findIndex(call => call.method === "agent.localInput");
            const localCall = localCallIndex >= 0 ? newCalls[localCallIndex] : undefined;
            const readbackCall = localCallIndex >= 0
              ? newCalls.slice(localCallIndex + 1).find(call => call.method === "device.observe")
              : undefined;
            const newPending = session.pending && session.pending.id !== pendingLocalInput.pendingId
              ? session.pending
              : undefined;
            const localFailure = localCall?.status === "failed"
              ? localCall.error
              : newPending?.reason && localInputErrorForCode(newPending.reason)
                ? newPending.reason
                : undefined;
            if (typeof localFailure === "string" && localFailure.trim()) {
              localInputPending.current = undefined;
              setError(localInputErrorMessage(localFailure));
            } else if (
              (localCall?.status === "done" && readbackCall?.status === "done")
              || newPending
              || session.status === "waiting_user"
              || session.status === "done"
              || session.status === "failed"
              || session.status === "cancelled"
            ) {
              localInputPending.current = undefined;
            }
          }
        }
        setSnapshot(current => current?.key === key && current.session.revision === session.revision
          ? current : { key, session });
      },
    );
  }

  // The sidebar drives sessionId: picking a history session sets it to the
  // engine id, starting a new one clears it. Home reacts to that single source
  // of truth — attaching and subscribing when an id appears, resetting the
  // conversation when it is cleared. The Engine owns the ID from the first message.
  useEffect(() => {
    followLatest.current = true;
    setUnread(false);
    if (!sessionId) {
      setEntries([]);
      setSnapshot(undefined);
      setError("");
      return;
    }
    if (!online || !selectedWorkspace) return;
    let cancelled = false;
    let unsubscribe: (() => void) | undefined;
    setEntries([]);
    setOpeningId(sessionId);
    setError("");
    void adapter.attach(sessionId, selectedWorkspace)
      .then(() => {
        if (cancelled || !isCurrentSelection(sessionId, selectedWorkspace, adapter)) return;
        unsubscribe = subscribeTo(sessionId, adapter, selectedWorkspace);
      })
      .catch(reason => {
        if (!cancelled && isCurrentSelection(sessionId, selectedWorkspace, adapter)) {
          setError(messageOf(reason));
        }
      })
      .finally(() => {
        if (!cancelled && isCurrentSelection(sessionId, selectedWorkspace, adapter)) {
          setOpeningId("");
        }
      });
    return () => {
      cancelled = true;
      unsubscribe?.();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, adapter, selectedWorkspace, online]);

  function fillExample(value: string) {
    if (agentDisabled || pendingStart) return;
    setChoice(undefined);
    setError("");
    setGuideOpen(false);
    setText(value);
    setChatOpen(true);
    sessionStorage.setItem(draftKey, value);
    composer.current?.focus();
  }

  async function send() {
    const value = text.trim();
    if (
      agentDisabled
      || !online
      || !value
      || sending
      || confirming
      || demonstrating
      || localInputSubmitting
      || pendingStart
      || pendingAskWaiting
      || modelBlocker
    ) return;
    setError("");
    setChoice(undefined);
    setGuideOpen(false);
    setChatOpen(true);
    if (sessionId) {
      if (!selectedWorkspace) return;
      await sendExisting(value);
      return;
    }
    if (!workspace) return;
    const intent = sessionIntent(value);
    if (intent === "library") {
      queueLibraryStart(value);
      return;
    }
    const target = resolveStartApp(value);
    if (target.external?.length) {
      const references = [...new Set(target.external.map(app => {
        const owner = studio.workspaces.find(item => item.workspaceId === app.workspaceId);
        const appName = app.name.trim() || app.appId?.trim() || "目标应用";
        return `「${appName}」（工作区「${owner?.name.trim() || app.workspaceId}」）`;
      }))];
      if (target.localMentioned) {
        setError(`这条任务同时提到了当前工作区的应用和其他工作区的 ${references.join("、")}。请明确一个目标；如需针对其他工作区，请先在左上角切换。`);
      } else if (references.length === 1) {
        setError(`这条任务提到的应用 ${references[0]} 属于其他工作区，请先在左上角切换到该工作区。`);
      } else {
        setError(`这条任务提到的应用属于其他工作区：${references.join("、")}。请先在左上角切换到要使用的工作区。`);
      }
      return;
    }
    if (target.app) {
      queueAppStart(target.app, value, intent);
      return;
    }
    if (!apps.length) {
      setError("当前工作区还没有应用，请先在应用管理中添加应用。");
      return;
    }
    setChoice({ text: value, intent });
  }

  function resolveStartApp(value: string): StartAppResolution {
    const localMatches = apps.filter(app => appMatchesText(app, value));
    const foreignMatches = studio.workspaces
      .filter(info => info.workspaceId !== workspace)
      .flatMap(info => workspaceApps(info, info.workspaceId))
      .filter(app => appMatchesText(app, value));
    if (localMatches.length === 0) {
      if (foreignMatches.length > 0) return { external: foreignMatches };
      return apps.length === 1 ? { app: apps[0] } : {};
    }
    if (localMatches.length > 1) return {};
    const local = localMatches[0];
    const localTokens = appMatchTokens(local, value);
    const distinctForeign = foreignMatches.filter(app =>
      [...appMatchTokens(app, value)].some(token => !localTokens.has(token)));
    if (distinctForeign.length > 0) {
      return { external: distinctForeign, localMentioned: true };
    }
    return { app: local };
  }

  async function sendExisting(value: string) {
    if (agentDisabled || !sessionId || !selectedWorkspace || localInputSubmitting) return;
    setSending(true);
    setDemonstration(undefined);
    clearLocalInputDraft();
    try {
      await adapter.send(sessionId, value);
      if (sessionStorage.getItem(draftKey)?.trim() === value) sessionStorage.removeItem(draftKey);
      if (isCurrentSelection(sessionId, selectedWorkspace, adapter)) {
        setText(current => current === value || current.trim() === value ? "" : current);
        followLatest.current = true;
      }
      if (
        activeSelection.current.workspace === selectedWorkspace
        && activeSelection.current.adapter === adapter
      ) {
        refreshList();
      }
    } catch (reason) {
      if (
        activeSelection.current.workspace === selectedWorkspace
        && activeSelection.current.adapter === adapter
        && activeSelection.current.sessionId === sessionId
      ) {
        setError(messageOf(reason));
      }
    } finally {
      setSending(false);
    }
  }

  function queueAppStart(app: WorkspaceView, value: string, intent: "explore" | "task") {
    if (agentDisabled || !workspace || sessionId || pendingStart) return false;
    const targetDevice = devices.find(item => item.deviceId === deviceId);
    if (deviceId && !targetDevice) {
      setError("目标设备离线，请重新选择或清空设备。");
      return false;
    }
    const packageTarget = preferredAppFor(app, targetDevice);
    const logicalId = app.appId?.trim() ?? "";
    const displayName = app.name.trim() || logicalId || "当前应用";
    if (!packageTarget && (targetDevice || !logicalId)) {
      if (targetDevice) {
        const kind = deviceKindLabel(targetDevice.kind);
        setError(`应用「${displayName}」未配置 ${platformLabel(targetDevice.platform)}${kind ? ` ${kind}` : ""} 对应的包名。请切换或清空设备，或先在应用管理中补充。`);
      } else if (appPackageNames(app).length > 1) {
        setError(`应用「${displayName}」在多个平台配置了不同包名且没有逻辑应用 ID，请先选择设备后再开始。`);
      } else {
        setError(`应用「${displayName}」缺少逻辑应用 ID 和平台包名，请先在应用管理中补充。`);
      }
      return false;
    }
    const displayPackage = packageTarget || logicalId || appPackageNames(app)[0] || "";
    const pendingAppName = duplicateNames.has(app.name.trim()) && displayPackage
      ? `${displayName} · ${displayPackage}`
      : displayName;
    setChoice(undefined);
    setGuideOpen(false);
    setChatOpen(true);
    setError("");
    setText("");
    updatePendingStart({
      token: ++pendingToken.current,
      workspaceId: workspace,
      text: value,
      appName: pendingAppName,
      intent,
      ...(logicalId ? { appId: logicalId } : {}),
      ...(packageTarget ? { app: packageTarget } : {}),
      ...(deviceId ? { deviceId } : {}),
    });
    return true;
  }

  function queueLibraryStart(value: string) {
    if (agentDisabled || !workspace || sessionId || pendingStart) return;
    setChoice(undefined);
    setGuideOpen(false);
    setChatOpen(true);
    setError("");
    setText("");
    updatePendingStart({
      token: ++pendingToken.current,
      workspaceId: workspace,
      text: value,
      intent: "library",
    });
  }

  async function sendPendingStart(pending: PendingStart) {
    if (agentDisabled) return;
    if (pendingSend.current === pending.token) return;
    if (!isCurrentSelection("", pending.workspaceId) || sessionId || selectedWorkspace !== pending.workspaceId) return;
    const selectedMainConnectionId = mainConnectionId || modelStatus?.defaultConnectionId || "";
    if (!selectedMainConnectionId) return;
    pendingSend.current = pending.token;
    setSending(true);
    setError("");
    setDemonstration(undefined);
    try {
      const created = await adapter.create({
        ...pending,
        mainConnectionId: selectedMainConnectionId,
      });
      if (!isCurrentSelection("", pending.workspaceId)) return;
      setSessionId(created.sessionId, selectedMainConnectionId, pending.workspaceId);
      if (sessionStorage.getItem(draftKey)?.trim() === pending.text) sessionStorage.removeItem(draftKey);
      setText(current => current.trim() === pending.text ? "" : current);
      followLatest.current = true;
      setChatOpen(true);
      setGuideOpen(false);
      refreshList();
    } catch (reason) {
      if (isCurrentSelection("", pending.workspaceId)) {
        setError(messageOf(reason));
        setText(current => current.trim() ? current : pending.text);
        setChatOpen(true);
      }
    } finally {
      if (pendingStartRef.current?.token === pending.token) updatePendingStart(undefined);
      if (pendingSend.current === pending.token) pendingSend.current = 0;
      setSending(false);
    }
  }

  function cancelPending() {
    if (sending) return;
    const pending = pendingStartRef.current;
    updatePendingStart(undefined);
    if (!pending) return;
    setText(current => current.trim() ? current : pending.text);
  }

  function chooseTargetApp(app: WorkspaceView) {
    if (choice) queueAppStart(app, choice.text, choice.intent);
  }

  function cancelChoice() {
    setChoice(undefined);
    composer.current?.focus();
  }

  function openAppCases() {
    if (pendingStart || !workspace) return;
    studio.navigate("cases", { workspaceId: workspace, casesTab: "mine" });
  }

  function configureApps() {
    if (pendingStart || !workspace) return;
    studio.navigate("settings", { workspaceId: workspace, settingsTab: "workspace" });
  }

  function openSample() {
    if (!exampleCase || pendingStart) return;
    setChoice(undefined);
    setError("");
    setChatOpen(false);
    setGuideOpen(true);
  }

  function backToApps() {
    setGuideOpen(false);
    setChatOpen(false);
  }

  function openRun(run: RunSummary) {
    studio.navigate("runs", {
      ...(workspace ? { workspaceId: workspace } : {}),
      runId: run.runId,
    });
  }

  function openConversationRun(runId: string) {
    const targetWorkspace = selectedWorkspace || workspace;
    studio.navigate("runs", {
      ...(targetWorkspace ? { workspaceId: targetWorkspace } : {}),
      runId,
    });
  }

  async function choose(entryId: string, optionId: string) {
    if (agentDisabled || !online || !sessionId || sending || confirming || demonstrating || localInputSubmitting) return;
    setConfirming(entryId);
    clearLocalInputDraft();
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
      agentDisabled
      || !online
      || !selectedWorkspace
      || !sessionId
      || sending
      || confirming
      || demonstrating
      || localInputSubmitting
    ) return;
    const active = demonstration;
    const key = attachmentKey(selectedWorkspace, sessionId);
    if (
      !active
      || active.key !== key
      || active.pendingId !== entryId
      || active.screen.observationId !== observationId
      || !Number.isInteger(nodeRef)
      || !active.screen.nodes.some(node =>
        node.ref === nodeRef && canDemonstrateNode(node))
      || !isCurrentSelection(sessionId, selectedWorkspace, adapter)
    ) return;
    const targetSessionId = sessionId;
    const targetWorkspace = selectedWorkspace;
    const targetAdapter = adapter;
    setDemonstrating(entryId);
    setDemonstration(undefined);
    clearLocalInputDraft();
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

  async function submitLocalInput(
    entryId: string,
    observationId: string,
    nodeRef: number,
  ) {
    if (
      agentDisabled
      || !online
      || !selectedWorkspace
      || !sessionId
      || sending
      || confirming
      || demonstrating
      || localInputSubmitting
    ) return;
    const active = demonstration;
    const current = progress;
    const target = effectiveLocalInputTarget;
    const key = attachmentKey(selectedWorkspace, sessionId);
    if (
      !active
      || !current
      || !target
      || active.key !== key
      || active.pendingId !== entryId
      || active.screen.observationId !== observationId
      || current.id !== sessionId
      || current.status !== "waiting_user"
      || current.pending?.id !== entryId
      || current.screen?.observationId !== observationId
      || target.observationId !== observationId
      || target.nodeRef !== nodeRef
      || !Number.isInteger(nodeRef)
      || nodeRef < 1
      || !active.screen.nodes.some(node => node.ref === nodeRef && canLocalInputNode(node))
      || !isCurrentSelection(sessionId, selectedWorkspace, adapter)
    ) {
      clearLocalInputDraft();
      return;
    }
    const value = localInputText;
    if (value.length === 0) return;
    const replace = localInputReplace;
    const targetSessionId = sessionId;
    const targetWorkspace = selectedWorkspace;
    const targetAdapter = adapter;
    const callIds = new Set<string>();
    for (const call of current.calls ?? []) {
      if (call.id) callIds.add(call.id);
    }
    localInputPending.current = {
      key,
      pendingId: entryId,
      callIds,
    };
    clearLocalInputDraft();
    setDemonstration(undefined);
    setLocalInputSubmitting(entryId);
    setError("");
    try {
      await targetAdapter.localInput(
        targetSessionId,
        observationId,
        nodeRef,
        value,
        replace,
      );
      if (
        activeSelection.current.sessionId === targetSessionId
        && activeSelection.current.workspace === targetWorkspace
        && activeSelection.current.adapter === targetAdapter
      ) {
        refreshList();
      }
    } catch (reason) {
      localInputPending.current = undefined;
      if (isCurrentSelection(targetSessionId, targetWorkspace, targetAdapter)) {
        setError(localInputErrorMessage(reason));
      }
    } finally {
      if (isCurrentSelection(targetSessionId, targetWorkspace, targetAdapter)) {
        setDemonstration(undefined);
        setLocalInputSubmitting("");
      }
    }
  }

  if (showFirstRun && exampleCase) {
    return (
      <FirstRun
        key={`${workspace}:${exampleCase}`}
        exampleCase={exampleCase}
        onOpenChat={() => {
          if (agentDisabled) return;
          setGuideOpen(false);
          setChatOpen(true);
        }}
        onCreateWorkspace={onCreateWorkspace}
        onBack={backToApps}
      />
    );
  }

  const activeRuns = allRuns.filter(run => isRunActive(run.status));
  const attention = allRuns.find(runNeedsAttention);
  const activeDemoKey = attachmentKey(selectedWorkspace, sessionId);
  const selectedDeviceId = sessionId ? progress?.target?.deviceId ?? "" : deviceId;
  const conversationDisabledReason = agentDisabled
    ? "当前工作区已关闭首页 Agent"
    : !online
      ? "引擎未连接"
      : sending
        ? "正在发送消息"
        : confirming
          ? "正在提交确认"
          : demonstrating
            ? "正在执行示范"
            : localInputSubmitting
              ? "正在提交本机输入"
              : undefined;
  const localInputControls: LocalInputControls = {
    observationId: effectiveLocalInputTarget?.observationId,
    nodeRef: effectiveLocalInputTarget?.nodeRef,
    text: localInputText,
    replace: localInputReplace,
    disabledReason: conversationDisabledReason,
    onSelectNode: selectLocalInputNode,
    onTextChange: value => setLocalInputText(value),
    onReplaceChange: value => setLocalInputReplace(value),
    onSubmit: (entryId, observationId, nodeRef) => {
      void submitLocalInput(entryId, observationId, nodeRef);
    },
  };

  const currentStatus = progress?.status ?? "";
  const busy = sessionIsRunning(progress);
  const lastTool = entries.findLast(entry => entry.kind === "tool" && entry.status === "running");
  const activity = lastTool?.kind === "tool"
    ? lastTool.title
    : currentStatus === "planning" || currentStatus === "input"
      ? "等待模型响应"
      : currentStatus === "observing" ? "正在观察界面" : "正在选择下一步";
  async function stop() {
    if (!sessionId || stopping || localInputSubmitting) return;
    setStopping(true);
    try {
      await adapter.cancel(sessionId);
      refreshList();
    } catch (reason) {
      if (isCurrentSelection(sessionId, selectedWorkspace, adapter)) setError(messageOf(reason));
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
        readOnly={agentDisabled}
        demonstration={active}
        demonstrating={demonstrating === entry.id}
        demoDisabledReason={conversationDisabledReason}
        localInput={active ? localInputControls : undefined}
        localInputSubmitting={localInputSubmitting === entry.id}
        onConfirm={choose}
        onDemonstrate={demonstrate}
        onOpenRun={openConversationRun}
      />
    );
  }

  const composerBlock = (
    <div className="home-composer">
      {!agentDisabled && reviewOpen && sessionId && (
        <DraftReview workspace={selectedWorkspace} sessionId={sessionId} onClose={() => setReviewOpen(false)} />
      )}
      {returnHash && (
        <Button size="sm" variant="ghost" icon={<ArrowLeft size={14} />}
          onClick={() => {
            if (pendingAsk) sessionStorage.removeItem(`vilox:ask:${pendingAsk.workspaceId}`);
            setPendingAsk(undefined);
            const target = returnHash;
            setReturnHash("");
            window.location.hash = target;
          }}>返回来源页面</Button>
      )}
      {unread && (
        <Button size="sm" variant="secondary" onClick={() => {
          followLatest.current = true;
          setUnread(false);
          if (scroller.current) scroller.current.scrollTop = scroller.current.scrollHeight;
        }}>查看新进展 ↓</Button>
      )}
      {progress?.waitingForInput && (
        <div className="home-turn-progress" role="status">等待指示</div>
      )}
      {busy && (
        <div className="home-turn-progress">
          <span role="status">{activity}</span>
          <Button
            size="sm"
            variant="secondary"
            disabled={stopping || Boolean(localInputSubmitting)}
            onClick={() => void stop()}
          >
            {stopping ? "正在停止…" : "停止任务"}
          </Button>
        </div>
      )}
      {!agentDisabled && choice && !sessionId && apps.length > 0 && (
        <div className="home-app-choice" role="group" aria-label="选择应用">
          <div className="home-app-choice-head">
            <div className="home-app-choice-title">
              <strong>这条任务要针对哪个应用？</strong>
              <p>{choice.text}</p>
            </div>
            <Button size="sm" variant="ghost" onClick={cancelChoice}>
              取消
            </Button>
          </div>
          <div className="home-app-choice-list">
            {apps.map((app, index) => {
              const label = app.name.trim() || app.appId?.trim() || "未命名应用";
              return (
                <button
                  key={`${app.appId || "app"}:${index}`}
                  type="button"
                  className="home-app-choice-item"
                  disabled={sending}
                  onClick={() => chooseTargetApp(app)}
                >
                  <span className="home-app-card-mark" aria-hidden="true">
                    <AppWindow size={15} strokeWidth={1.75} />
                  </span>
                  <span className="home-app-choice-copy">
                    <strong>{label}</strong>
                    <span>{appMetaLabel(app, duplicateNames.has(app.name.trim()))}</span>
                  </span>
                  <ArrowUpRight size={14} strokeWidth={1.75} aria-hidden="true" />
                </button>
              );
            })}
          </div>
        </div>
      )}
      {agentDisabled ? (
        <p className="home-loop-note" role="status">
          当前工作区已关闭首页 Agent，历史会话仍可只读查看。可在
          {" "}
          <Button
            size="sm"
            variant="ghost"
            onClick={() => studio.navigate("settings", {
              workspaceId: selectedWorkspace || workspace,
              settingsTab: "workspace",
            })}
          >
            工作区设置
          </Button>
          {" "}
          中重新启用。
        </p>
      ) : (
        <div className="home-input-dock">
          <textarea
            ref={composer}
            className="home-composer-input"
            rows={2}
            autoFocus={chatOpen}
            disabled={Boolean(pendingStart)}
            value={text}
            placeholder={busy ? "补充这次任务的要求…" : sessionId ? "继续追问，或交代下一项任务…" : "描述测试目标、查历史，或调整设置…"}
            onChange={event => {
              if (choice) setChoice(undefined);
              setText(event.target.value);
              sessionStorage.setItem(draftKey, event.target.value);
              if (pendingAskWaiting && pendingAsk) {
                sessionStorage.removeItem(`vilox:ask:${pendingAsk.workspaceId}`);
                appliedAsk.current = {
                  id: pendingAsk.id,
                  key: draftKey,
                  base: event.target.value,
                  value: event.target.value,
                };
              }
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
                workspace={selectedWorkspace}
                disabled={Boolean(pendingStart)}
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
                  value={selectedDeviceId}
                  disabled={!online || Boolean(sessionId) || Boolean(pendingStart)}
                  onChange={event => setDeviceId(event.target.value)}
                >
                  <option value="">{sessionId ? "未指定设备" : "选择设备"}</option>
                  {selectedDeviceId && !devices.some(item => item.deviceId === selectedDeviceId) && (
                    <option value={selectedDeviceId}>目标设备离线</option>
                  )}
                  {devices.map(item => (
                    <option key={item.deviceId} value={item.deviceId}>{deviceLabel(item)}</option>
                  ))}
                </Select>
              </span>
            </div>
            <div className="home-composer-actions">
              <button
                type="button"
                className="home-send"
                aria-label="发送"
                disabled={!canSend}
                title={modelBlocker || (sending ? "正在发送" : localInputSubmitting ? "正在提交本机输入" : "发送")}
                onClick={() => void send()}
              >
                {sending
                  ? <LoaderCircle className="home-send-spinner" size={16} strokeWidth={1.75} />
                  : <ArrowUp size={16} strokeWidth={2} />}
              </button>
            </div>
          </div>
        </div>
      )}
      {!online && (
        <p className="home-loop-note">Engine 未连接，恢复连接后才能在这个会话里执行。</p>
      )}
      {!agentDisabled && online && modelBlocker && (
        <p className="home-loop-note">{modelBlocker}</p>
      )}
    </div>
  );

  const sampleName = sampleApp?.name.trim() || "";
  const sampleLabel = sampleName && sampleName.toLowerCase() !== "lab" ? `${sampleName} 示例` : "Lab 示例";
  const appsTitle = apps.length > 1 ? "当前工作区的应用" : "当前应用";

  if (!showChat) {
    const ready = devices.filter(item => deviceStatus(item).selectable);
    const selected = ready.find(item => item.deviceId === selectedDeviceId);
    const deviceSummary = studio.devicesStatus === "loading" ? "正在读取设备"
      : studio.devicesStatus === "error" ? "检查设备连接"
      : devices.length ? `${ready.length} / ${devices.length} 台设备可用` : "连接设备";
    return (
      <div className="home">
        <PageHeader
          title="首页"
          actions={
            <div className="home-header-actions">
              {sampleApp && exampleCase && (
                <Button
                  variant="ghost"
                  icon={<Play size={15} />}
                  disabled={sending || Boolean(pendingStart)}
                  onClick={openSample}
                >
                  {sampleLabel}
                </Button>
              )}
              <Button variant="ghost" size="sm" icon={<Smartphone size={15} />}
                onClick={() => studio.navigate("devices", { deviceId: selectedDeviceId || undefined })}>
                {deviceSummary}
              </Button>
            </div>
          }
        />
        <div className="home-console">
          <div className="home-console-inner">
            <div className="home-overview">
              <h2>{workspaceInfo?.name || "工作区"}</h2>
              <div className="home-header-actions">
                {apps.length > 0 && (
                  <Button variant="secondary" icon={<FileText size={15} />}
                    disabled={Boolean(pendingStart)} onClick={openAppCases}>
                    查看用例
                  </Button>
                )}
                <Button variant="primary" icon={<Plus size={16} />}
                  disabledReason={!online ? "引擎未连接" : !workspace ? "先选择工作区" : pendingStart ? "正在创建会话" : undefined}
                  onClick={() => setLaunchDevice(selected?.deviceId ?? "")}>
                  新建运行
                </Button>
              </div>
            </div>
            {activeRuns.length > 0 && (
              <div className="home-running" aria-label="正在运行">
                {activeRuns.map(run => (
                  <button
                    key={run.runId}
                    type="button"
                    className="home-running-row"
                    onClick={() => openRun(run)}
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
                <button type="button" className="home-running-row" onClick={() => openRun(attention)}>
                  <span className="home-running-meta">最近异常</span>
                  <span className="home-running-title">{runTitle(attention)}</span>
                  <Badge tone={runStatus(attention.status).tone}>{runStatus(attention.status).label}</Badge>
                  {attention.evidenceIncomplete && <Badge tone="warn">缺证</Badge>}
                  {!!attention.cleanupErrors?.length && <Badge tone="warn">清理异常</Badge>}
                  <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" className="home-running-go" />
                </button>
              </div>
            )}
            {launchDevice !== undefined && (
              <RunLauncher open initialDeviceId={launchDevice} onClose={() => setLaunchDevice(undefined)} />
            )}
            {composerBlock}
            {error && <ConversationError message={error} />}
            {!agentDisabled && (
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
            )}
            <section className="home-apps" aria-labelledby="home-apps-heading">
              <div className="home-apps-head">
                <h3 id="home-apps-heading" className="home-apps-title">{appsTitle}</h3>
                <div className="home-apps-actions">
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<Settings2 size={14} />}
                    disabled={Boolean(pendingStart)}
                    onClick={configureApps}
                  >
                    {apps.length > 0 ? "应用管理" : "添加应用"}
                  </Button>
                </div>
              </div>
              {apps.length > 0 ? (
                <div className="home-app-grid">
                  {apps.map((app, index) => {
                    const label = app.name.trim() || app.appId?.trim() || "未命名应用";
                    const meta = appMetaLabel(app, duplicateNames.has(app.name.trim()));
                    const isSample = app === sampleApp;
                    return (
                      <article className="home-app-card" key={`${app.appId || "app"}:${index}`}>
                        <div className="home-app-card-head">
                          <span className="home-app-card-mark" aria-hidden="true">
                            <AppWindow size={16} strokeWidth={1.75} />
                          </span>
                          <div className="home-app-card-copy">
                            <strong title={label}>{label}</strong>
                            <span title={meta}>{meta}</span>
                          </div>
                          {isSample && <Badge tone="info">示例</Badge>}
                        </div>
                        {isSample && exampleCase && (
                          <div className="home-app-card-foot">
                            <Button size="sm" variant="secondary" icon={<Play size={13} />} onClick={openSample}>
                              运行第一个示例
                            </Button>
                          </div>
                        )}
                      </article>
                    );
                  })}
                </div>
              ) : (
                <div className="home-apps-empty">
                  <span>当前工作区还没有应用。添加应用后，即可直接描述测试目标。</span>
                  <Button size="sm" variant="secondary" onClick={configureApps}>
                    添加应用
                  </Button>
                </div>
              )}
            </section>
            {!agentDisabled && (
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
          </div>
        </div>
      </div>
    );
  }

  const pendingLabel = !online
    ? "等待引擎连接…"
    : modelBlocker
      ? modelBlocker
      : sending
        ? "正在创建会话…"
        : pendingStart?.intent === "library"
          ? "开始只读查询会话"
          : pendingStart?.appName
            ? `目标应用：${pendingStart.appName}`
            : "开始新会话";

  return (
    <div className="home">
      <PageHeader
        title="首页"
        actions={
          <div className="home-header-actions">
            {agentDisabled && sessionId && (
              <Button size="sm" variant="ghost" icon={<ArrowLeft size={14} />} onClick={controller.clearSession}>
                返回首页
              </Button>
            )}
            {targetAppName && (
              <Badge
                tone="muted"
                title={[targetAppId, targetPackage].filter(Boolean).join(" · ") || undefined}
              >
                {targetAppName}
              </Badge>
            )}
            {progress?.library && <Badge tone="muted">只读查询</Badge>}
            <Badge tone={online ? "ok" : "warn"}>
              {online ? "会话已接入" : "引擎未连接"}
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
            {!agentDisabled && pendingStart && (
              <div className="home-pending">
                <div className="home-message home-message--user">
                  <div className="home-user-bubble">{pendingStart.text}</div>
                </div>
                <div className="home-pending-status" role="status">
                  <LoaderCircle className="home-send-spinner" size={15} strokeWidth={1.75} aria-hidden="true" />
                  <span>{pendingLabel}</span>
                  {!sending && (
                    <Button size="sm" variant="ghost" onClick={cancelPending}>
                      取消
                    </Button>
                  )}
                </div>
              </div>
            )}
            {sessionId && empty && !pendingStart && (
              <div className="home-chat-loading" role="status">
                <LoaderCircle className="home-send-spinner" size={16} strokeWidth={1.75} aria-hidden="true" />
                <span>{online ? "正在读取会话…" : "等待引擎连接…"}</span>
              </div>
            )}
          </div>
          {sessionId && !busy && !agentDisabled && (
            <div className="home-plugin-actions"><PluginActions placement="conversation" /></div>
          )}
          {error && <ConversationError message={error} />}
        </div>
        {sessionId && (
          <SessionActions workspace={selectedWorkspace} calls={progress?.calls} draft={progress?.draftAvailability}
            agentDisabled={agentDisabled}
            onReview={() => {
              if (!agentDisabled) setReviewOpen(true);
            }} />
        )}
        {composerBlock}
        </div>
      </div>
    </div>
  );
}
