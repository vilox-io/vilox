import { useEffect, useRef, useState } from "react";
import { call, requestReference, type StudioRequestReference } from "../bridge";
import { formatLosslessJSON, parseLosslessJSON } from "../lossless-json";
import { StreamDecoder } from "./StreamDecoder";
import type {
  NetworkDecoder,
  NetworkDecoderContext,
  NetworkFlowDecodeResult,
  FlowDecodeOutput,
} from "../generated/protocol";

const statusLabels = {
  decoded: "已解码",
  partial: "部分结果",
  unsupported: "暂不支持",
  error: "解析失败",
};
const choiceKey = (decoder: NetworkDecoder) =>
  `${decoder.pluginId}:${decoder.pluginVersion}:${decoder.decoderId}`;

export function NetworkDecoderResult({
  result,
  pluginName,
}: {
  result: NetworkFlowDecodeResult;
  pluginName: string;
}) {
  const output = parseLosslessJSON(result.outputJSON) as FlowDecodeOutput;
  return (
    <div className="notice notice-block" role="status">
      <h4>
        {pluginName} · {statusLabels[output.status]}
      </h4>
      <p>
        来源：<code>{result.pluginId}</code> · 版本{" "}
        <code>{result.pluginVersion}</code> · decoder{" "}
        <code>{result.decoderId}</code>
      </p>
      <p>
        流量 <code>{output.flowId}</code> · 结果证据{" "}
        <code>{result.evidenceId}</code>
      </p>
      {output.status !== "decoded" && (
        <p className="warning-text">
          业务详情未完整解码。原始流量与证据仍可在下方查看。
        </p>
      )}
      {!output.sections.length && <p>此解码器没有提供适用的详情。</p>}
      {output.sections.map((section) => (
        <details key={section.id} open={section.status !== "decoded"}>
          <summary>
            {section.title} · {statusLabels[section.status]}
          </summary>
          {section.error && (
            <p className="warning-text">
              <code>{section.error.code}</code> · {section.error.message}
            </p>
          )}
          {!!section.evidenceIds?.length && (
            <p>
              来源证据：
              {section.evidenceIds.map((id) => (
                <code key={id}>{id} </code>
              ))}
            </p>
          )}
          {section.data && <pre>{formatLosslessJSON(section.data)}</pre>}
        </details>
      ))}
    </div>
  );
}

export function NetworkDecoderPanel({
  workspace,
  flowId,
  online,
}: {
  workspace: string;
  flowId: string;
  online: boolean;
}) {
  const [catalog, setCatalog] = useState<NetworkDecoder[]>([]);
  const [choice, setChoice] = useState("");
  const [contexts, setContexts] = useState<NetworkDecoderContext[]>([]);
  const [contextId, setContextId] = useState("");
  const [configuration, setConfiguration] = useState("{}");
  const [contextError, setContextError] = useState("");
  const [pendingContext, setPendingContext] =
    useState<StudioRequestReference>();
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<{
    value: NetworkFlowDecodeResult;
    name: string;
  } | null>(null);
  const generation = useRef(0);
  useEffect(() => {
    const version = ++generation.current;
    setCatalog([]);
    setContexts([]);
    setChoice("");
    setContextId("");
    setResult(null);
    setError("");
    setContextError("");
    setBusy(false);
    if (!online) {
      setLoading(false);
      return;
    }
    setLoading(true);
    void call("network.decoder.context.list", workspace, {})
      .then((values) => {
        if (generation.current === version) setContexts(values);
      })
      .catch((failure) => {
        if (generation.current === version)
          setContextError(
            failure instanceof Error ? failure.message : "上下文列表读取失败",
          );
      });
    void call("network.decoders", workspace)
      .then((decoders) => {
        if (generation.current === version) setCatalog(decoders);
      })
      .catch((failure) => {
        if (generation.current === version)
          setError(
            failure instanceof Error ? failure.message : "解码器目录读取失败",
          );
      })
      .finally(() => {
        if (generation.current === version) setLoading(false);
      });
    return () => {
      generation.current++;
    };
  }, [workspace, flowId, online, refresh]);
  const selected = catalog.find((decoder) => choiceKey(decoder) === choice);
  const compatible = contexts.filter(
    (item) =>
      item.workspaceId === workspace &&
      item.pluginId === selected?.pluginId &&
      item.pluginVersion === selected?.pluginVersion &&
      item.decoderId === selected?.decoderId,
  );
  const selectedContext = compatible.find(
    (item) => item.contextId === contextId,
  );
  function acceptContext(value: NetworkDecoderContext) {
    if (
      !selected ||
      value.workspaceId !== workspace ||
      value.pluginId !== selected.pluginId ||
      value.pluginVersion !== selected.pluginVersion ||
      value.decoderId !== selected.decoderId
    )
      throw new Error("上下文回执不属于当前工作区和解码器版本");
    setContexts((previous) => [
      ...previous.filter((item) => item.contextId !== value.contextId),
      value,
    ]);
    setContextId(value.contextId);
    setPendingContext(undefined);
  }
  async function createContext() {
    if (!online || !selected || busy || pendingContext) return;
    let value: unknown;
    try {
      value = JSON.parse(configuration);
      if (!value || typeof value !== "object" || Array.isArray(value))
        throw new Error("上下文配置须为 JSON object");
    } catch (failure) {
      setContextError(failure instanceof Error ? failure.message : "JSON 无效");
      return;
    }
    const request = requestReference(
        "network.decoder.context.create",
        workspace,
      ),
      version = generation.current;
    setBusy(true);
    setContextError("");
    setPendingContext(request);
    try {
      const created = await call(
        "network.decoder.context.create",
        workspace,
        {
          pluginId: selected.pluginId,
          pluginVersion: selected.pluginVersion,
          decoderId: selected.decoderId,
          configuration: value as Record<string, unknown>,
        },
        request.requestId,
      );
      if (generation.current === version) acceptContext(created);
    } catch (failure) {
      if (generation.current === version)
        setContextError(
          (failure instanceof Error ? failure.message : "创建未确认") +
            "；请核查原请求，不会自动重新创建。",
        );
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  async function readContext() {
    if (!pendingContext || busy || !online) return;
    const request = pendingContext,
      version = generation.current;
    setBusy(true);
    try {
      const receipt = await call("request.status", request.workspaceId, {
        method: request.method,
        requestId: request.requestId,
      });
      if (generation.current !== version) return;
      if (receipt.status !== "complete" || !receipt.result) {
        setContextError("原上下文创建仍未确认。");
        return;
      }
      if (receipt.result.error) {
        setContextError("原创建已失败：" + receipt.result.error.code);
        setPendingContext(undefined);
        return;
      }
      acceptContext(receipt.result.result as unknown as NetworkDecoderContext);
    } catch (failure) {
      if (generation.current === version)
        setContextError(
          failure instanceof Error ? failure.message : "原请求读取失败",
        );
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  async function decode() {
    if (
      !online ||
      !selected?.enabled ||
      selected.problem ||
      busy ||
      (contextId && !selectedContext)
    )
      return;
    const version = generation.current;
    setBusy(true);
    setError("");
    setResult(null);
    try {
      const value = await call("network.decodeFlow", workspace, {
        flowId,
        pluginId: selected.pluginId,
        pluginVersion: selected.pluginVersion,
        decoderId: selected.decoderId,
        ...(selectedContext ? { contextId: selectedContext.contextId } : {}),
      });
      if (generation.current === version)
        setResult({ value, name: selected.pluginName });
    } catch (failure) {
      if (generation.current === version)
        setError(failure instanceof Error ? failure.message : "插件解码失败");
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  return (
    <section className="details-card" aria-label="插件业务详情">
      <h3>插件业务详情</h3>
      <p className="muted">
        选择已安装插件的解码器。它会读取此工作区内该请求的完整已存证据，结果附带插件来源。
      </p>
      <label>
        解码器
        <select
          aria-label="选择业务解码器"
          disabled={!online || loading || busy || !!pendingContext}
          value={choice}
          onChange={(event) => {
            setChoice(event.target.value);
            setContextId("");
            setResult(null);
            setError("");
          }}
        >
          <option value="">请选择解码器</option>
          {catalog.map((decoder) => (
            <option
              key={choiceKey(decoder)}
              value={choiceKey(decoder)}
              disabled={!decoder.enabled || !!decoder.problem}
            >
              {decoder.pluginName} {decoder.pluginVersion} · {decoder.title}
              {!decoder.enabled
                ? "（已禁用）"
                : decoder.problem
                  ? "（不可用）"
                  : ""}
            </option>
          ))}
        </select>
      </label>
      {selected && (
        <details>
          <summary>显式解码上下文</summary>
          <label>
            上下文
            <select
              aria-label="选择解码上下文"
              value={contextId}
              disabled={!online || busy}
              onChange={(event) => {
                setContextId(event.target.value);
                setResult(null);
              }}
            >
              <option value="">无配置上下文</option>
              {compatible.map((item) => (
                <option key={item.contextId} value={item.contextId}>
                  {item.contextId} · {item.hash.slice(0, 12)}
                </option>
              ))}
            </select>
          </label>
          {selectedContext && (
            <p>
              固定 hash：<code>{selectedContext.hash}</code> · 证据{" "}
              <code>{selectedContext.evidenceId}</code>
            </p>
          )}
          <p className="muted">
            只使用明确选定的不可变上下文；空选择不携带配置。配置须符合此插件当前版本的正式
            schema。
          </p>
          <textarea
            className="code-editor"
            aria-label="新解码上下文 JSON"
            value={configuration}
            disabled={busy || !!pendingContext}
            onChange={(event) => setConfiguration(event.target.value)}
          />
          <button
            disabled={!online || busy || !!pendingContext}
            onClick={() => void createContext()}
          >
            创建并选定不可变上下文
          </button>
          {pendingContext && (
            <p>
              <code>{pendingContext.requestId}</code>
              <button
                disabled={!online || busy}
                onClick={() => void readContext()}
              >
                只读核查上下文创建
              </button>
            </p>
          )}
          {contextError && <p role="alert">{contextError}</p>}
        </details>
      )}
      <button
        disabled={!online || loading || busy || !!pendingContext}
        onClick={() => setRefresh((value) => value + 1)}
      >
        刷新解码器
      </button>
      <button
        disabled={!online || !selected?.enabled || !!selected.problem || busy}
        onClick={() => void decode()}
      >
        {busy ? "正在解码…" : "解码此请求"}
      </button>
      {!loading && !catalog.length && (
        <p className="muted">尚无已安装并声明业务详情能力的解码器。</p>
      )}
      {error && (
        <p role="alert" className="warning-text">
          {error}。原始流量展示仍可使用。
        </p>
      )}
      {result && (
        <NetworkDecoderResult result={result.value} pluginName={result.name} />
      )}
      <StreamDecoder
        workspace={workspace}
        flowId={flowId}
        online={online}
        decoder={selected}
        context={selectedContext}
        contextValid={!contextId || !!selectedContext}
      />
    </section>
  );
}
