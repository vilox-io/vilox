import { useEffect, useMemo, useState } from "react";
import { ChevronDown, Cpu, KeyRound, LoaderCircle, Settings2 } from "lucide-react";
import { call } from "../../bridge";
import type {
  ModelConnection,
  ModelSettings as ModelSettingsResult,
} from "../../generated/protocol";
import { useStudio } from "../../StudioContext";
import { Badge, Menu, toast, type MenuItem } from "../../ui";

export type ModelSwitcherLoadState = "idle" | "loading" | "ready" | "error";

export interface ModelSwitcherStatus {
  workspace: string;
  loadState: ModelSwitcherLoadState;
  connectionIds: string[];
  defaultConnectionId: string;
}

// Settings remain valid only for the workspace and connection state that
// requested them, so a late response cannot seed a newly selected workspace.
interface ModelSnapshot {
  workspace: string;
  online: boolean;
  loadState: ModelSwitcherLoadState;
  settings?: ModelSettingsResult;
}

const EMPTY_CONNECTIONS: ModelConnection[] = [];

function modelName(connection: ModelConnection) {
  return connection.model || connection.connectionId;
}

export interface ModelSwitcherProps {
  workspace?: string;
  disabled?: boolean;
  sessionId?: string;
  mainConnectionId?: string;
  mainConnectionLoaded: boolean;
  onSelect: (connectionId: string) => void;
  onStatusChange?: (status: ModelSwitcherStatus) => void;
}

export function ModelSwitcher({
  workspace: workspaceOverride,
  disabled = false,
  sessionId = "",
  mainConnectionId = "",
  mainConnectionLoaded,
  onSelect,
  onStatusChange,
}: ModelSwitcherProps) {
  const { online, workspace: studioWorkspace, navigate } = useStudio();
  const workspace = workspaceOverride ?? studioWorkspace;
  const [snapshot, setSnapshot] = useState<ModelSnapshot>({
    workspace: "",
    online: false,
    loadState: "idle",
  });

  useEffect(() => {
    if (!online || !workspace) {
      setSnapshot({ workspace, online, loadState: "idle" });
      return;
    }
    let active = true;
    setSnapshot({ workspace, online, loadState: "loading" });
    void call("model.get", workspace, {}).then((result: ModelSettingsResult) => {
      if (!active) return;
      setSnapshot({ workspace, online, loadState: "ready", settings: result });
    }).catch(() => {
      if (!active) return;
      setSnapshot({ workspace, online, loadState: "error" });
    });
    return () => { active = false; };
  }, [online, workspace]);

  const scoped = snapshot.workspace === workspace && snapshot.online === online;
  const loadState: ModelSwitcherLoadState = scoped
    ? snapshot.loadState
    : online && workspace
      ? "loading"
      : "idle";
  const settings = scoped ? snapshot.settings : undefined;
  const connections = settings?.connections ?? EMPTY_CONNECTIONS;
  const connectionIds = useMemo(
    () => connections.map(connection => connection.connectionId),
    [connections],
  );
  const workspaceDefaultId = settings?.bindings.generate || "";
  const locked = Boolean(sessionId);
  const selectionDisabled = locked || disabled;
  const sessionMainLoading = locked && !mainConnectionLoaded;
  const currentId = sessionMainLoading ? "" : mainConnectionId || workspaceDefaultId;
  const current = connections.find(connection => connection.connectionId === currentId);

  useEffect(() => {
    onStatusChange?.({
      workspace,
      loadState,
      connectionIds,
      defaultConnectionId: workspaceDefaultId,
    });
  }, [connectionIds, loadState, onStatusChange, workspace, workspaceDefaultId]);

  useEffect(() => {
    if (!online || !workspace) return;
    if (loadState !== "ready" || locked) return;
    const selectionValid = !mainConnectionId || connectionIds.includes(mainConnectionId);
    if (selectionValid && mainConnectionId) return;
    if (workspaceDefaultId && connectionIds.includes(workspaceDefaultId)) {
      onSelect(workspaceDefaultId);
    }
  }, [
    connectionIds,
    loadState,
    locked,
    mainConnectionId,
    online,
    onSelect,
    workspace,
    workspaceDefaultId,
  ]);

  function choose(connection: ModelConnection) {
    if (selectionDisabled || connection.connectionId === currentId) return;
    onSelect(connection.connectionId);
    toast(`本次会话主模型将使用 ${modelName(connection)}`, "ok");
  }

  const lockedReason = locked
    ? "本次会话主模型已固定，新建会话后可切换"
    : disabled
      ? "会话正在创建，主模型已确定"
      : undefined;
  const items: MenuItem[] = connections.map(connection => {
    const isCurrent = connection.connectionId === currentId;
    return {
      label: (
        <span className={"home-model-option" + (isCurrent ? " is-current" : "")}>
          <span className="home-model-option-copy">
            <span className="home-model-option-name">{modelName(connection)}</span>
            <span className="home-model-option-provider">{connection.provider}</span>
          </span>
          <span className="home-model-option-meta">
            {connection.reasoningEffort && (
              <Badge tone="muted">{connection.reasoningEffort}</Badge>
            )}
            {!connection.apiKeySet && (
              <Badge tone="warn" title="该连接尚未配置 API Key">
                <span className="home-model-key-missing">
                  <KeyRound size={11} strokeWidth={2} aria-hidden="true" />
                  缺少密钥
                </span>
              </Badge>
            )}
            {isCurrent && <Badge tone="info">{locked ? "主模型已固定" : "本次会话主模型"}</Badge>}
          </span>
        </span>
      ),
      onSelect: () => choose(connection),
      disabledReason: lockedReason,
    };
  });

  const triggerLabel = current ? modelName(current) : currentId || "选择本次会话主模型";
  const sessionBadge = locked ? "主模型已固定" : "本次会话主模型";
  const triggerTitle = current
    ? `${current.provider} · ${current.endpoint} · ${locked ? "本次会话主模型已固定" : "仅用于本次会话"}`
    : currentId
      ? `${currentId} · ${locked ? "本次会话主模型已固定" : "仅用于本次会话"}`
      : "选择本次会话主模型";

  if (!online) {
    return (
      <span className="home-model-trigger home-model-trigger--disabled">
        <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">模型待连接</span>
      </span>
    );
  }

  if (!workspace) {
    return (
      <span className="home-model-trigger home-model-trigger--disabled">
        <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">未选择工作区</span>
      </span>
    );
  }

  if (sessionMainLoading) {
    return (
      <span
        className="home-model-trigger home-model-trigger--disabled"
        title="正在读取本次会话主模型"
      >
        <LoaderCircle className="home-model-spinner" size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">读取会话主模型…</span>
      </span>
    );
  }

  if (loadState === "loading" || loadState === "idle") {
    return (
      <span className="home-model-trigger home-model-trigger--disabled">
        <LoaderCircle className="home-model-spinner" size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">读取模型…</span>
      </span>
    );
  }

  if (loadState === "error") {
    return (
      <button
        type="button"
        className="home-model-trigger home-model-trigger--empty"
        title="模型读取失败，前往设置检查"
        onClick={() => navigate("settings", { workspaceId: workspace, settingsTab: "model" })}
      >
        <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">模型读取失败</span>
        <Settings2 size={13} strokeWidth={1.75} aria-hidden="true" />
      </button>
    );
  }

  if (connections.length === 0) {
    if (locked && mainConnectionId) {
      return (
        <div className="home-model-switcher">
          <span
            className="home-model-trigger home-model-trigger--disabled"
            title={`${mainConnectionId} · 本次会话主模型已固定`}
          >
            <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
            <span className="home-model-trigger-name">{mainConnectionId}</span>
            <Badge tone="info">主模型已固定</Badge>
          </span>
        </div>
      );
    }
    return (
      <button
        type="button"
        className="home-model-trigger home-model-trigger--empty"
        title="前往设置添加模型连接"
        onClick={() => navigate("settings", { workspaceId: workspace, settingsTab: "model" })}
      >
        <Settings2 size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">未配置模型</span>
      </button>
    );
  }

  return (
    <div className="home-model-switcher">
      <Menu
        ariaLabel={locked ? "本次会话主模型（已固定）" : "选择本次会话主模型"}
        trigger={
          <span
            className="home-model-trigger-content"
            title={triggerTitle}
          >
            <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
            <span className="home-model-trigger-name">{triggerLabel}</span>
            {current?.reasoningEffort && (
              <Badge tone="muted">{current.reasoningEffort}</Badge>
            )}
            <Badge tone="info">{sessionBadge}</Badge>
            <ChevronDown className="home-model-trigger-chevron" size={13} strokeWidth={1.75} aria-hidden="true" />
          </span>
        }
        items={items}
      />
    </div>
  );
}
