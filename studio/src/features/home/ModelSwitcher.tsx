import { useEffect, useRef, useState } from "react";
import { ChevronDown, Cpu, KeyRound, LoaderCircle, Settings2 } from "lucide-react";
import { call } from "../../bridge";
import type {
  ModelConnection,
  ModelSettings as ModelSettingsResult,
} from "../../generated/protocol";
import { useStudio } from "../../StudioContext";
import { Badge, Menu, toast, type MenuItem } from "../../ui";

type LoadState = "idle" | "loading" | "ready" | "error";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function modelName(connection: ModelConnection) {
  return connection.model || connection.connectionId;
}

export function ModelSwitcher() {
  const { online, workspace, navigate } = useStudio();
  const [settings, setSettings] = useState<ModelSettingsResult>();
  const [loadState, setLoadState] = useState<LoadState>("idle");
  const [switching, setSwitching] = useState("");
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;

  useEffect(() => {
    setSettings(undefined);
    setSwitching("");
    if (!online || !workspace) {
      setLoadState("idle");
      return;
    }
    let active = true;
    setLoadState("loading");
    void call("model.get", workspace, {}).then((result: ModelSettingsResult) => {
      if (!active) return;
      setSettings(result);
      setLoadState("ready");
    }).catch(() => {
      if (!active) return;
      setLoadState("error");
    });
    return () => { active = false; };
  }, [online, workspace]);

  const connections = settings?.connections ?? [];
  const currentId = settings?.bindings.generate ?? "";
  const current = connections.find(connection => connection.connectionId === currentId);

  async function choose(connection: ModelConnection) {
    if (!workspace || switching || connection.connectionId === currentId) return;
    const requestedWorkspace = workspace;
    setSwitching(connection.connectionId);
    try {
      const result = await call("model.set", workspace, {
        bindGenerate: connection.connectionId,
      }) as ModelSettingsResult;
      if (requestedWorkspace !== workspaceRef.current) return;
      setSettings(result);
      toast(`后续回复将使用 ${modelName(connection)}`, "ok");
    } catch (reason) {
      if (requestedWorkspace === workspaceRef.current) {
        toast(messageOf(reason), "err");
      }
    } finally {
      if (requestedWorkspace === workspaceRef.current) setSwitching("");
    }
  }

  const triggerLabel = current ? modelName(current) : "选择生成模型";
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
            {isCurrent && <Badge tone="info">当前</Badge>}
          </span>
        </span>
      ),
      onSelect: () => void choose(connection),
      disabledReason: switching ? "正在切换模型" : undefined,
    };
  });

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
        onClick={() => navigate("settings", { settingsTab: "model" })}
      >
        <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">模型读取失败</span>
        <Settings2 size={13} strokeWidth={1.75} aria-hidden="true" />
      </button>
    );
  }

  if (connections.length === 0) {
    return (
      <button
        type="button"
        className="home-model-trigger home-model-trigger--empty"
        title="前往设置添加模型连接"
        onClick={() => navigate("settings", { settingsTab: "model" })}
      >
        <Settings2 size={14} strokeWidth={1.75} aria-hidden="true" />
        <span className="home-model-trigger-name">未配置模型</span>
      </button>
    );
  }

  return (
    <div className="home-model-switcher">
      <Menu
        ariaLabel="切换生成模型"
        trigger={
          <span
            className="home-model-trigger-content"
            title={current ? `${current.provider} · ${current.endpoint}` : "选择生成模型"}
          >
            {switching
              ? <LoaderCircle className="home-model-spinner" size={14} strokeWidth={1.75} aria-hidden="true" />
              : <Cpu size={14} strokeWidth={1.75} aria-hidden="true" />}
            <span className="home-model-trigger-name">{switching ? "切换中…" : triggerLabel}</span>
            {current?.reasoningEffort && !switching && (
              <Badge tone="muted">{current.reasoningEffort}</Badge>
            )}
            <ChevronDown className="home-model-trigger-chevron" size={13} strokeWidth={1.75} aria-hidden="true" />
          </span>
        }
        items={items}
      />
    </div>
  );
}
