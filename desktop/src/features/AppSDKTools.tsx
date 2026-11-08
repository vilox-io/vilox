import { useEffect, useRef, useState } from "react";
import { call, requestReference, type StudioRequestReference } from "../bridge";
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

type Pending = {
  request: StudioRequestReference;
  kind: "connect" | "call" | "close";
  app: string;
  pluginId: string;
  pluginVersion: string;
  bridgeId: string;
  inputId?: string;
  sdkSessionId?: string;
};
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
}) {
  const identity = JSON.stringify([
    workspace,
    device.deviceId,
    hold?.holdId,
    hold?.epoch,
    device.control?.sessionId,
  ]);
  const storageKey = "vilox:app-sdk-request:" + identity;
  const [catalog, setCatalog] = useState<AppSDKBridge[]>([]),
    [choice, setChoice] = useState("");
  const [app, setApp] = useState(observedApp),
    [expected, setExpected] = useState("");
  const [session, setSession] = useState<AppSDKSession>(),
    [toolId, setToolId] = useState("");
  const [parameters, setParameters] = useState("{}"),
    [result, setResult] = useState<AppSDKCallResult>();
  const [pending, setPending] = useState<Pending>(),
    [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const [attempted, setAttempted] = useState(false),
    [scopeClosed, setScopeClosed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const visit = useRef(0),
    active = useRef(false);
  useEffect(() => {
    const version = ++visit.current;
    setSession(undefined);
    setResult(undefined);
    setPending(undefined);
    setChoice("");
    setToolId("");
    setApp(observedApp);
    setError("");
    setBusy(false);
    setAttempted(false);
    setScopeClosed(false);
    active.current = false;
    try {
      const raw = window.localStorage.getItem(storageKey);
      if (raw) {
        const value = JSON.parse(raw) as Pending;
        if (
          value.request.workspaceId !== workspace ||
          !["connect", "call", "close"].includes(value.kind) ||
          value.request.method !== "device.app.sdk." + value.kind ||
          !value.request.requestId
        )
          throw new Error("SDK 原请求定位信息无效");
        setPending(value);
        setAttempted(true);
      }
    } catch (cause) {
      setError(
        cause instanceof Error ? cause.message : "SDK 原请求定位信息不可读",
      );
    }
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
    if (!session && !pending) setApp(observedApp);
  }, [observedApp]);
  const selected = catalog.find((item) => keyOf(item) === choice);
  const tool = session?.tools.find((item) => item.id === toolId);
  const recordingMode =
    !!recording &&
    (!!recording.view.pending ||
      recording.view.busy ||
      (!!recording.view.value && recording.view.value.state !== "stopped"));
  const recordingReady =
    !recordingMode ||
    (recording?.view.value?.state === "recording" &&
      !recording.view.pending &&
      !recording.view.busy &&
      !recording.view.value.pendingOperationId &&
      recording.view.sdk?.result.settlement !== "unknown");
  const recordedSDK = recording?.view.sdk;
  useEffect(() => {
    if (!recordedSDK) return;
    if (session && recordedSDK.result.sdkSessionId !== session.sdkSessionId) {
      setError("原录制 SDK 回执与当前发现会话不一致，未作为当前工具结果展示。");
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
    !pending &&
    !active.current &&
    !scopeClosed &&
    session?.state !== "closed" &&
    result?.settlement !== "unknown" &&
    result?.input?.settlement !== "interrupted";
  function remember(value: Pending) {
    // Store the original locator before dispatch; tool arguments stay in Engine.
    window.localStorage.setItem(storageKey, JSON.stringify(value));
    setPending(value);
    setAttempted(true);
  }
  function forget() {
    setPending(undefined);
    try {
      window.localStorage.removeItem(storageKey);
    } catch {
      setError(
        "原请求已确认，但本地定位信息未能清除；重新打开时将再次只读核查。",
      );
    }
  }
  function showCall(receipt: AppSDKCallResult) {
    setResult(receipt);
    setError("");
    if (
      receipt.settlement === "unknown" ||
      receipt.input?.settlement === "interrupted"
    ) {
      setSession((previous) =>
        previous ? { ...previous, state: "unresolved" } : previous,
      );
      setError(
        "App 内函数效果未确认；原操作保持 pending/incomplete，不会再次 Call。",
      );
    }
  }
  function accept(value: unknown, original: Pending) {
    if (original.kind === "connect") {
      const connected = value as AppSDKSession;
      if (
        !hold ||
        connected.deviceId !== device.deviceId ||
        connected.holdId !== hold.holdId ||
        connected.epoch !== hold.epoch ||
        connected.nativeSessionId !== device.control?.sessionId ||
        connected.app !== original.app ||
        connected.pluginId !== original.pluginId ||
        connected.pluginVersion !== original.pluginVersion ||
        connected.bridgeId !== original.bridgeId
      )
        throw new Error("SDK 回执不属于原设备、hold、App 或插件版本");
      setSession(connected);
      setToolId("");
      setResult(undefined);
    } else if (original.kind === "call") {
      const receipt = value as AppSDKCallResult;
      if (
        receipt.sdkSessionId !== original.sdkSessionId ||
        (receipt.input && receipt.input.inputId !== original.inputId)
      )
        throw new Error("SDK 工具回执与原会话或 inputId 不一致");
      showCall(receipt);
    } else {
      if (!(value as { closed?: boolean })?.closed)
        throw new Error("SDK 关闭尚未确认");
      setScopeClosed(true);
      setSession((previous) =>
        previous ? { ...previous, state: "closed" } : previous,
      );
    }
    forget();
  }
  async function execute(kind: Pending["kind"]) {
    if (active.current || busy || pending || !online || !hold) return;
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
            setError(
              "录制未提供 SDK 终局回执；保留原 operationId，请只读核查录制状态，不会再次 Call。",
            );
            return;
          }
          if (value.sdk.sdkSessionId !== sdkSessionId)
            throw new Error("SDK 录制回执与原发现会话不一致");
          showCall(value.sdk);
        } catch (cause) {
          if (visit.current === version)
            setError(
              (cause instanceof Error ? cause.message : "SDK 录制回执未确认") +
                "；原录制操作不重发，请只读核查原录制请求。",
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
    const method = "device.app.sdk." + kind;
    const request = requestReference(method, workspace),
      version = visit.current;
    const original: Pending = {
      request,
      kind,
      app: kind === "connect" ? app.trim() : (session?.app ?? app),
      pluginId:
        kind === "connect" ? selected!.pluginId : (session?.pluginId ?? ""),
      pluginVersion:
        kind === "connect"
          ? selected!.pluginVersion
          : (session?.pluginVersion ?? ""),
      bridgeId:
        kind === "connect" ? selected!.bridgeId : (session?.bridgeId ?? ""),
      ...(kind === "call"
        ? { inputId: crypto.randomUUID(), sdkSessionId: session!.sdkSessionId }
        : {}),
    };
    try {
      remember(original);
    } catch {
      setError("无法保留原 SDK 请求定位信息，尚未派发。");
      return;
    }
    active.current = true;
    setBusy(true);
    setError("");
    await perform(async () => {
      try {
        let value: unknown;
        if (kind === "connect")
          value = await call(
            "device.app.sdk.connect",
            workspace,
            {
              holdId: hold.holdId,
              app: original.app,
              request: {
                pluginId: original.pluginId,
                pluginVersion: original.pluginVersion,
                bridgeId: original.bridgeId,
                ...(expected.trim()
                  ? { expectedSDKDeviceId: expected.trim() }
                  : {}),
              },
            },
            request.requestId,
          );
        else if (kind === "call")
          value = await call(
            "device.app.sdk.call",
            workspace,
            {
              holdId: hold.holdId,
              app: original.app,
              request: {
                pluginId: original.pluginId,
                pluginVersion: original.pluginVersion,
                bridgeId: original.bridgeId,
                inputId: original.inputId!,
                tool: tool!.id,
                params,
                ...(expected.trim()
                  ? { expectedSDKDeviceId: expected.trim() }
                  : {}),
              },
            },
            request.requestId,
          );
        else
          value = await call(
            "device.app.sdk.close",
            workspace,
            { holdId: hold.holdId },
            request.requestId,
          );
        if (visit.current === version) accept(value, original);
      } catch (cause) {
        if (visit.current === version)
          setError(
            (cause instanceof Error ? cause.message : "SDK 回执未确认") +
              "；请只读核查原请求，不会自动重发。",
          );
        throw cause;
      } finally {
        if (visit.current === version) {
          active.current = false;
          setBusy(false);
        }
      }
    });
  }
  async function readOriginal() {
    if (!pending || busy || active.current || !online) return;
    const original = pending,
      version = visit.current;
    active.current = true;
    setBusy(true);
    setError("");
    await perform(async () => {
      try {
        const value = await call("request.status", workspace, {
          method: original.request.method,
          requestId: original.request.requestId,
        });
        if (visit.current !== version) return;
        if (value.status !== "complete" || !value.result) {
          setError("原 SDK 请求仍未确认；保留 inputId，不重放。");
          return;
        }
        if (value.result.error) {
          setError(
            value.result.error.code +
              " · 原请求已返回错误；不能据此宣称 App 内函数已停止。",
          );
          if (original.kind === "call")
            setSession((previous) =>
              previous ? { ...previous, state: "unresolved" } : previous,
            );
          forget();
          return;
        }
        accept(value.result.result, original);
      } finally {
        if (visit.current === version) {
          active.current = false;
          setBusy(false);
        }
      }
    });
  }
  return (
    <details className="details-card app-sdk-tools">
      <summary>App SDK 工具</summary>
      <p className="muted">
        使用本手工 hold
        的设备通道。连接后读取实际工具目录；写入与效果未知的工具进入同一持久输入账本。
      </p>
      {!hold || !ready ? (
        <p>
          {hold
            ? "当前手工会话尚未就绪或有其他未结算操作；暂不接收新的 SDK 调用。"
            : "先明确接管本设备并更新画面；当前不允许新的 SDK 调用。"}
        </p>
      ) : null}
      <label>
        SDK bridge
        <select
          aria-label="选择 App SDK bridge"
          value={choice}
          disabled={!available || (!!session && session.state !== "closed")}
          onChange={(event) => setChoice(event.target.value)}
        >
          <option value="">请选择已安装的 bridge</option>
          {catalog.map((item) => (
            <option
              key={keyOf(item)}
              value={keyOf(item)}
              disabled={!item.enabled || !!item.problem}
            >
              {item.title} · {item.pluginId} {item.pluginVersion} ·{" "}
              {item.bridgeId}
              {item.problem ? " · " + item.problem : ""}
            </option>
          ))}
        </select>
      </label>
      <label>
        授权 App
        <input
          aria-label="App SDK 目标 App"
          value={app}
          disabled={!available || (!!session && session.state !== "closed")}
          onChange={(event) => setApp(event.target.value)}
        />
      </label>
      <label>
        预期 SDK deviceId（共享宿主通道时必填）
        <input
          aria-label="预期 SDK deviceId"
          value={expected}
          disabled={!available || (!!session && session.state !== "closed")}
          onChange={(event) => setExpected(event.target.value)}
        />
      </label>
      <div className="actions">
        <button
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
        </button>
        <button
          disabled={
            !online || busy || !!pending || !hold || !attempted || scopeClosed
          }
          onClick={() => void execute("close")}
        >
          关闭本 hold 的 SDK 通道
        </button>
        <button
          disabled={!online || busy || !!pending}
          onClick={() => setRefresh((value) => value + 1)}
        >
          刷新 bridge 目录
        </button>
      </div>
      {scopeClosed && (
        <p>
          本 hold 的 SDK
          通道已关闭。需要新连接时，请明确结束当前控制，再建立新的手工会话。
        </p>
      )}
      {session && (
        <>
          <p>
            SDK 会话 <code>{session.sdkSessionId}</code> · {session.state} · App{" "}
            {session.app} · manifest <code>{session.manifestHash}</code>
          </p>
          <details>
            <summary>实际握手身份</summary>
            <pre>{json(session.identity)}</pre>
          </details>
          <label>
            实际发现工具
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
                  {item.title} · {item.effect}
                </option>
              ))}
            </select>
          </label>
          {tool && (
            <>
              <p>
                {tool.description} · effect <strong>{tool.effect}</strong>
              </p>
              <details>
                <summary>参数 schema</summary>
                <pre>{json(tool.parameters)}</pre>
              </details>
              <textarea
                className="code-editor"
                aria-label="App SDK 工具参数 JSON"
                value={parameters}
                disabled={!available}
                onChange={(event) => setParameters(event.target.value)}
              />
              <button
                disabled={!available || session.state !== "ready"}
                onClick={() => void execute("call")}
              >
                调用选定工具
                {tool.effect !== "read" ? "（写入或效果未知）" : "（只读）"}
              </button>
            </>
          )}
        </>
      )}
      {pending && (
        <p role="status">
          原请求 <code>{pending.request.requestId}</code>
          {pending.inputId && (
            <>
              {" "}
              · input <code>{pending.inputId}</code>
            </>
          )}
          <button
            disabled={!online || busy}
            onClick={() => void readOriginal()}
          >
            只读核查原 SDK 请求
          </button>
        </p>
      )}
      {recordingMode && (
        <p role="status">
          SDK 调用通过 Engine 录制：
          {recording?.view.value?.state || "请求待确认"}
          {recording?.view.value?.pendingOperationId && (
            <>
              {" "}
              · 原 operationId{" "}
              <code>{recording.view.value.pendingOperationId}</code> ·
              pending/incomplete，停止不会将它保存成成功步骤。
            </>
          )}
          {recordedSDK && (
            <>
              {" "}
              · 已读回原操作 <code>{recordedSDK.operationId}</code>
            </>
          )}
        </p>
      )}
      {recordingMode &&
        result?.effect === "read" &&
        result.settlement === "completed" && (
          <p>
            已完成的只读 SDK 调用可录制为操作；它不是断言，不新增 requires
            义务。
          </p>
        )}
      {error && <p role="alert">{error}</p>}
      {result && (
        <div
          role={result.settlement === "unknown" ? "alert" : "status"}
          className={
            result.settlement === "unknown" ? "warning-text" : undefined
          }
        >
          <p>
            效果分类 {result.effect} · 回执 {result.settlement} · 已派发{" "}
            {String(result.dispatched)}
            {result.errorCode ? " · " + result.errorCode : ""}
          </p>
          {result.input && (
            <p>
              原输入 <code>{result.input.inputId}</code> ·{" "}
              {result.input.settlement} · certainty {result.input.certaintyMode}
            </p>
          )}
          {result.result !== undefined && <pre>{json(result.result)}</pre>}
        </div>
      )}
      <p className="muted">
        关闭 bridge/socket 只结清本地通道资源；未确认的 App
        内函数继续保留隔离，不能据此恢复写入。
      </p>
    </details>
  );
}
