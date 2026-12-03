import { useEffect, useRef, useState } from "react";
import { Cable, RefreshCw } from "lucide-react";
import { call } from "../bridge";
import type {
  AppSDKBridge,
  AppSDKCallResult,
  AppSDKSession,
  Device,
  Hold,
  RecordingInputResult,
} from "../generated/protocol";
import type { Perform } from "../types";
import type { RecordingSDKParams, RecordingView } from "../recording-client";
import { json } from "../components/ui";
import {
  Badge,
  Banner,
  Button,
  EmptyState,
  Field,
  PageHeader,
  Skeleton,
} from "../ui";
import "../styles/settings.css";

const keyOf = (item: AppSDKBridge) =>
  JSON.stringify([item.pluginId, item.pluginVersion, item.bridgeId]);

export function AppSDKTools({
  workspace,
  device,
  hold,
  online,
  ready,
  observedApp,
  perform,
  recording,
  embedded = false,
}: {
  workspace: string;
  device: Device;
  hold: Hold | null;
  online: boolean;
  ready: boolean;
  observedApp: string;
  perform: Perform;
  recording?: {
    view: RecordingView;
    call: (params: RecordingSDKParams) => Promise<RecordingInputResult>;
  };
  embedded?: boolean;
}) {
  const identity = JSON.stringify([
    workspace,
    device.deviceId,
    hold?.holdId,
    hold?.epoch,
    device.control?.sessionId,
  ]);
  const [catalog, setCatalog] = useState<AppSDKBridge[]>([]),
    [choice, setChoice] = useState("");
  const [app, setApp] = useState(observedApp),
    [expected, setExpected] = useState("");
  const [session, setSession] = useState<AppSDKSession>(),
    [toolId, setToolId] = useState("");
  const [parameters, setParameters] = useState("{}"),
    [result, setResult] = useState<AppSDKCallResult>();
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const [scopeClosed, setScopeClosed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const visit = useRef(0),
    active = useRef(false);
  useEffect(() => {
    const version = ++visit.current;
    setSession(undefined);
    setResult(undefined);
    setChoice("");
    setToolId("");
    setApp(observedApp);
    setError("");
    setBusy(false);
    setScopeClosed(false);
    active.current = false;
    return () => {
      if (visit.current === version) visit.current++;
      active.current = false;
    };
  }, [identity]);
  useEffect(() => {
    let disposed = false;
    setCatalog([]);
    if (online)
      void call("plugin.deviceBridges", workspace, {})
        .then((values) => {
          if (!disposed) setCatalog(values);
        })
        .catch((cause) => {
          if (!disposed)
            setError(
              cause instanceof Error
                ? cause.message
                : "SDK bridge 目录读取失败",
            );
        });
    return () => {
      disposed = true;
    };
  }, [workspace, online, refresh]);
  useEffect(() => {
    if (!session) setApp(observedApp);
  }, [observedApp]);
  const selected = catalog.find((item) => keyOf(item) === choice);
  const tool = session?.tools.find((item) => item.id === toolId);
  const recordingMode =
    !!recording &&
    (recording.view.busy ||
      (!!recording.view.value && recording.view.value.state !== "stopped"));
  const recordingReady =
    !recordingMode ||
    (recording?.view.value?.state === "recording" && !recording.view.busy);
  const recordedSDK = recording?.view.sdk;
  useEffect(() => {
    if (!recordedSDK) return;
    if (session && recordedSDK.result.sdkSessionId !== session.sdkSessionId) {
      setError("原录制结果与当前发现会话不一致，未作为当前工具结果展示。");
      return;
    }
    showCall(recordedSDK.result);
  }, [recordedSDK, session?.sdkSessionId, identity]);
  const available =
    online &&
    ready &&
    recordingReady &&
    !!hold &&
    !busy &&
    !active.current &&
    !scopeClosed &&
    session?.state !== "closed";
  function showCall(receipt: AppSDKCallResult) {
    setResult(receipt);
    setError("");
    if (receipt.settlement !== "completed")
      setError(`${receipt.errorCode ?? "SDK 调用失败"} · 本次调用未完成。`);
  }
  function accept(
    value: unknown,
    kind: "connect" | "call" | "close",
    expectedInputId?: string,
  ) {
    if (kind === "connect") {
      const connected = value as AppSDKSession;
      if (
        !hold ||
        connected.deviceId !== device.deviceId ||
        connected.holdId !== hold.holdId ||
        connected.epoch !== hold.epoch ||
        connected.nativeSessionId !== device.control?.sessionId ||
        connected.app !== app.trim() ||
        connected.pluginId !== selected!.pluginId ||
        connected.pluginVersion !== selected!.pluginVersion ||
        connected.bridgeId !== selected!.bridgeId
      )
        throw new Error("SDK 结果与当前设备、设备占用、App 或插件版本不一致");
      setSession(connected);
      setToolId("");
      setResult(undefined);
    } else if (kind === "call") {
      const receipt = value as AppSDKCallResult;
      if (
        receipt.sdkSessionId !== session!.sdkSessionId ||
        (receipt.input && receipt.input.inputId !== expectedInputId)
      )
        throw new Error("SDK 工具结果与当前会话或 inputId 不一致");
      showCall(receipt);
    } else {
      if (!(value as { closed?: boolean })?.closed)
        throw new Error("SDK 关闭尚未确认");
      setScopeClosed(true);
      setSession((previous) =>
        previous ? { ...previous, state: "closed" } : previous,
      );
    }
  }
  async function execute(kind: "connect" | "call" | "close") {
    if (active.current || busy || !online || !hold) return;
    if (kind !== "close" && !available) return;
    if (
      kind === "connect" &&
      (!selected?.enabled || selected.problem || !app.trim())
    )
      return;
    if (kind === "call" && (session?.state !== "ready" || !tool)) return;
    let params: Record<string, unknown> = {};
    if (kind === "call") {
      try {
        const value: unknown = JSON.parse(parameters);
        if (!value || typeof value !== "object" || Array.isArray(value))
          throw new Error("工具参数须为 JSON object");
        params = value as Record<string, unknown>;
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : "工具参数 JSON 无效");
        return;
      }
    }
    if (kind === "call" && recordingMode) {
      const version = visit.current,
        sdkSessionId = session!.sdkSessionId;
      active.current = true;
      setBusy(true);
      setError("");
      await perform(async () => {
        try {
          const value = await recording!.call({
            pluginId: session!.pluginId,
            pluginVersion: session!.pluginVersion,
            bridgeId: session!.bridgeId,
            tool: tool!.id,
            params,
            app: session!.app,
            ...(expected.trim()
              ? { expectedSDKDeviceId: expected.trim() }
              : {}),
          });
          if (visit.current !== version) return;
          if (!value.sdk) {
            setError("录制未提供 SDK 结果。");
            return;
          }
          if (value.sdk.sdkSessionId !== sdkSessionId)
            throw new Error("SDK 录制结果与原发现会话不一致");
          showCall(value.sdk);
        } catch (cause) {
          if (visit.current === version)
            setError(
              cause instanceof Error ? cause.message : "SDK 录制请求失败",
            );
          throw cause;
        } finally {
          if (visit.current === version) {
            active.current = false;
            setBusy(false);
          }
        }
      });
      return;
    }
    const version = visit.current;
    const inputId = kind === "call" ? crypto.randomUUID() : undefined;
    active.current = true;
    setBusy(true);
    setError("");
    await perform(async () => {
      try {
        let value: unknown;
        if (kind === "connect")
          value = await call("device.app.sdk.connect", workspace, {
            holdId: hold.holdId,
            app: app.trim(),
            request: {
              pluginId: selected!.pluginId,
              pluginVersion: selected!.pluginVersion,
              bridgeId: selected!.bridgeId,
              ...(expected.trim()
                ? { expectedSDKDeviceId: expected.trim() }
                : {}),
            },
          });
        else if (kind === "call")
          value = await call("device.app.sdk.call", workspace, {
            holdId: hold.holdId,
            app: session!.app,
            request: {
              pluginId: session!.pluginId,
              pluginVersion: session!.pluginVersion,
              bridgeId: session!.bridgeId,
              inputId: inputId!,
              tool: tool!.id,
              params,
              ...(expected.trim()
                ? { expectedSDKDeviceId: expected.trim() }
                : {}),
            },
          });
        else
          value = await call("device.app.sdk.close", workspace, {
            holdId: hold.holdId,
          });
        if (visit.current === version) accept(value, kind, inputId);
      } catch (cause) {
        if (visit.current === version)
          setError(cause instanceof Error ? cause.message : "SDK 请求失败");
        throw cause;
      } finally {
        if (visit.current === version) {
          active.current = false;
          setBusy(false);
        }
      }
    });
  }
  const sessionLabel = !session
    ? "空闲"
    : session.state === "ready"
      ? "运行中"
      : session.state === "closed"
        ? "已结束"
        : "需要准备";
  const sessionTone = !session
    ? "muted"
    : session.state === "ready"
      ? "ok"
      : session.state === "closed"
        ? "muted"
        : "warn";
  const effectLabel = (effect: string) =>
    effect === "read" ? "只读" : "写入或外部作用";
  const resultLabel = (value: string) =>
    (
      ({
        completed: "通过",
        success: "通过",
        failed: "失败",
        fail: "失败",
        skipped: "跳过",
        running: "运行中",
        cancelled: "已取消",
      }) as Record<string, string>
    )[value] ?? value;
  const header = (
    <div>
      <h2>App SDK 工具</h2>
      <p>连接 App SDK 桥，发现并调用设备工具。</p>
    </div>
  );
  return (
    <section className={"app-sdk-tools" + (embedded ? " is-embedded" : "")}>
      {embedded ? (
        <div className="sdk-embedded-head">
          {header}
          <Badge tone={sessionTone}>{sessionLabel}</Badge>
        </div>
      ) : (
        <PageHeader
          title="App SDK 工具"
          description="连接 App SDK 桥，发现并调用设备工具。"
          actions={<Badge tone={sessionTone}>{sessionLabel}</Badge>}
        />
      )}
      {!hold || !ready ? (
        <Banner tone="warn">
          {hold
            ? "手工会话尚未就绪，暂不接收新的 SDK 调用。"
            : "先接管设备并更新画面，再使用 App SDK 工具。"}
        </Banner>
      ) : null}
      <section className="settings-section">
        <div className="settings-section-head">
          <div>
            <h3>SDK 桥</h3>
            <p className="settings-note">每个桥独立显示版本与可用状态。</p>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            icon={<RefreshCw size={16} strokeWidth={1.75} />}
            disabled={!online || busy}
            onClick={() => setRefresh((value) => value + 1)}
          >
            刷新
          </Button>
        </div>
        {catalog.length ? (
          <div className="sdk-list">
            {catalog.map((item) => (
              <button
                type="button"
                aria-pressed={choice === keyOf(item)}
                className={
                  "sdk-card" + (choice === keyOf(item) ? " is-selected" : "")
                }
                key={keyOf(item)}
                disabled={
                  !available ||
                  (!!session && session.state !== "closed") ||
                  !item.enabled ||
                  !!item.problem
                }
                onClick={() => setChoice(keyOf(item))}
              >
                <span className="sdk-card-head">
                  <strong>{item.title}</strong>
                  <span className="sdk-badges">
                    <Badge tone="muted">{item.pluginVersion}</Badge>
                    <Badge
                      tone={
                        item.problem ? "err" : item.enabled ? "ok" : "muted"
                      }
                    >
                      {item.problem ? "不可用" : item.enabled ? "启用" : "停用"}
                    </Badge>
                  </span>
                </span>
                <span className="sdk-card-meta">
                  <code>{item.pluginId}</code> · {item.bridgeId}
                </span>
                {item.problem && (
                  <small className="settings-error">{item.problem}</small>
                )}
              </button>
            ))}
          </div>
        ) : (
          <EmptyState
            icon={<Cable size={32} strokeWidth={1.75} />}
            title="没有可用的桥"
            description="安装带 App SDK 桥的插件后刷新。"
          />
        )}
      </section>
      <section className="settings-section sdk-connect">
        <h3>连接</h3>
        <div className="settings-form">
          <Field label="授权 App" hint="设备上已接入 SDK 的 App。">
            <input
              aria-label="App SDK 目标 App"
              value={app}
              disabled={!available || (!!session && session.state !== "closed")}
              onChange={(event) => setApp(event.target.value)}
            />
          </Field>
          <Field label="SDK deviceId" hint="共享宿主通道时必填。">
            <input
              aria-label="预期 SDK deviceId"
              value={expected}
              disabled={!available || (!!session && session.state !== "closed")}
              onChange={(event) => setExpected(event.target.value)}
            />
          </Field>
        </div>
        <div className="settings-actions">
          <Button
            type="button"
            variant={session?.state === "ready" ? "secondary" : "primary"}
            disabled={
              !available ||
              !selected?.enabled ||
              !!selected.problem ||
              !app.trim() ||
              (!!session && session.state !== "closed")
            }
            onClick={() => void execute("connect")}
          >
            连接并发现工具
          </Button>
          <Button
            type="button"
            variant="secondary"
            disabled={!online || busy || !hold || scopeClosed}
            onClick={() => void execute("close")}
          >
            关闭 SDK 通道
          </Button>
        </div>
      </section>
      {scopeClosed && (
        <Banner tone="warn">SDK 通道已关闭；需要时重新建立手工会话。</Banner>
      )}
      {session && (
        <section className="settings-section sdk-session">
          <div className="settings-section-head">
            <div>
              <h3>SDK 会话</h3>
              <p className="settings-note">连接后读取实际工具目录。</p>
            </div>
            <Badge tone={sessionTone}>{sessionLabel}</Badge>
          </div>
          <dl className="settings-definition">
            <div>
              <dt>会话</dt>
              <dd>
                <code>{session.sdkSessionId}</code>
              </dd>
            </div>
            <div>
              <dt>App</dt>
              <dd>{session.app}</dd>
            </div>
            <div>
              <dt>版本</dt>
              <dd>
                <code>{session.manifestHash}</code>
              </dd>
            </div>
          </dl>
          <Field label="工具" hint="选择此会话实际发现的工具。">
            <select
              aria-label="选择 App SDK 工具"
              value={toolId}
              disabled={!available || session.state !== "ready"}
              onChange={(event) => {
                setToolId(event.target.value);
                setResult(undefined);
              }}
            >
              <option value="">请选择工具</option>
              {session.tools.map((item) => (
                <option key={item.id} value={item.id}>
                  {item.title} · {effectLabel(item.effect)}
                </option>
              ))}
            </select>
          </Field>
          {tool && (
            <>
              <div className="sdk-tool-summary">
                <div>
                  <h4>{tool.title}</h4>
                  <p>{tool.description}</p>
                </div>
                <Badge tone={tool.effect === "read" ? "muted" : "warn"}>
                  {effectLabel(tool.effect)}
                </Badge>
              </div>
              <div className="sdk-code-block">
                <span>参数 schema</span>
                <pre>{json(tool.parameters)}</pre>
              </div>
              <Field label="参数 JSON" hint="须为 JSON object。">
                <textarea
                  className="code-editor"
                  aria-label="App SDK 工具参数 JSON"
                  value={parameters}
                  disabled={!available}
                  onChange={(event) => setParameters(event.target.value)}
                />
              </Field>
              <div className="settings-actions">
                <Button
                  type="button"
                  variant="primary"
                  disabled={!available || session.state !== "ready"}
                  onClick={() => void execute("call")}
                >
                  调用工具
                </Button>
              </div>
            </>
          )}
          <div className="sdk-code-block">
            <span>握手身份</span>
            <pre>{json(session.identity)}</pre>
          </div>
        </section>
      )}
      {recordingMode && (
        <Banner tone="info">
          SDK 调用正在录制：{recording?.view.value?.state || "录制中"}
          {recordedSDK && (
            <>
              {" "}
              · 操作 <code>{recordedSDK.operationId}</code>
            </>
          )}
        </Banner>
      )}
      {recordingMode &&
        result?.effect === "read" &&
        result.settlement === "completed" && (
          <p className="settings-note">只读调用可录制为操作，不新增断言。</p>
        )}
      {error && <Banner tone="err">{error}</Banner>}
      {result && (
        <section className="settings-section sdk-result" role="status">
          <h3>结果</h3>
          <dl className="settings-definition">
            <div>
              <dt>效果</dt>
              <dd>{effectLabel(result.effect)}</dd>
            </div>
            <div>
              <dt>结果</dt>
              <dd>{resultLabel(result.settlement)}</dd>
            </div>
            <div>
              <dt>已派发</dt>
              <dd>{String(result.dispatched)}</dd>
            </div>
            {result.errorCode && (
              <div>
                <dt>错误</dt>
                <dd>
                  <code>{result.errorCode}</code>
                </dd>
              </div>
            )}
            {result.input && (
              <>
                <div>
                  <dt>输入</dt>
                  <dd>
                    <code>{result.input.inputId}</code>
                  </dd>
                </div>
                <div>
                  <dt>输入结果</dt>
                  <dd>{resultLabel(result.input.settlement)}</dd>
                </div>
              </>
            )}
          </dl>
          {result.result !== undefined && (
            <pre className="sdk-result-json">{json(result.result)}</pre>
          )}
        </section>
      )}
      <p className="settings-note">关闭桥或 socket 只释放本地通道资源。</p>
    </section>
  );
}
