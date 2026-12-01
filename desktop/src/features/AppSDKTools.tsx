import { useEffect, useRef, useState } from "react";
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
    (recording?.view.value?.state === "recording" &&
      !recording.view.busy);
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
    !active.current &&
    !scopeClosed &&
    session?.state !== "closed";
  function showCall(receipt: AppSDKCallResult) {
    setResult(receipt);
    setError("");
    if (receipt.settlement !== "completed")
      setError(
        `${receipt.errorCode ?? "SDK 调用失败"} · 本次调用未完成。`,
      );
  }
  function accept(value: unknown, kind: "connect" | "call" | "close", expectedInputId?: string) {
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
        throw new Error("SDK 回执与当前设备、hold、App 或插件版本不一致");
      setSession(connected);
      setToolId("");
      setResult(undefined);
    } else if (kind === "call") {
      const receipt = value as AppSDKCallResult;
      if (
        receipt.sdkSessionId !== session!.sdkSessionId ||
        (receipt.input && receipt.input.inputId !== expectedInputId)
      )
        throw new Error("SDK 工具回执与当前会话或 inputId 不一致");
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
            setError(
              "录制未提供 SDK 回执。",
            );
            return;
          }
          if (value.sdk.sdkSessionId !== sdkSessionId)
            throw new Error("SDK 录制回执与原发现会话不一致");
          showCall(value.sdk);
        } catch (cause) {
          if (visit.current === version)
            setError(
              (cause instanceof Error ? cause.message : "SDK 录制请求失败"),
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
          value = await call(
            "device.app.sdk.connect",
            workspace,
            {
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
            },
          );
        else if (kind === "call")
          value = await call(
            "device.app.sdk.call",
            workspace,
            {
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
            },
          );
        else
          value = await call(
            "device.app.sdk.close",
            workspace,
            { holdId: hold.holdId },
          );
        if (visit.current === version) accept(value, kind, inputId);
      } catch (cause) {
        if (visit.current === version)
          setError(
            (cause instanceof Error ? cause.message : "SDK 请求失败"),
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
  return (
    <details className="details-card app-sdk-tools">
      <summary>App SDK 工具</summary>
      <p className="muted">
        使用本手工 hold
        的设备通道。连接后读取实际工具目录；写入或外部作用的调用记录在设备输入账本中。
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
            !online || busy || !hold || scopeClosed
          }
          onClick={() => void execute("close")}
        >
          关闭本 hold 的 SDK 通道
        </button>
        <button
          disabled={!online || busy}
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
                {tool.effect !== "read" ? "（写入或外部作用）" : "（只读）"}
              </button>
            </>
          )}
        </>
      )}
      {recordingMode && (
        <p role="status">
          SDK 调用通过 Engine 录制：
          {recording?.view.value?.state || "录制中"}
          {recordedSDK && (
            <>
              {" "}
              · 录制操作 <code>{recordedSDK.operationId}</code>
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
        <div role="status">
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
        关闭 bridge/socket 只关闭本地通道资源。
      </p>
    </details>
  );
}
