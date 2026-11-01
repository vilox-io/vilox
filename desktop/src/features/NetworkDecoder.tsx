import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import { json } from "../components/ui";
import type { NetworkDecoder, NetworkFlowDecodeResult } from "../generated/protocol";

const statusLabels = { decoded: "已解码", partial: "部分结果", unsupported: "暂不支持", error: "解析失败" };
const choiceKey = (decoder: NetworkDecoder) => `${decoder.pluginId}:${decoder.pluginVersion}:${decoder.decoderId}`;

export function NetworkDecoderResult({ result, pluginName }: { result: NetworkFlowDecodeResult; pluginName: string }) {
  return <div className="notice notice-block" role="status">
    <h4>{pluginName} · {statusLabels[result.output.status]}</h4>
    <p>来源：<code>{result.pluginId}</code> · 版本 <code>{result.pluginVersion}</code> · decoder <code>{result.decoderId}</code></p>
    <p>流量 <code>{result.output.flowId}</code> · 结果证据 <code>{result.evidenceId}</code></p>
    {result.output.status !== "decoded" && <p className="warning-text">业务详情未完整解码。原始流量与证据仍可在下方查看。</p>}
    {!result.output.sections.length && <p>此解码器没有提供适用的详情。</p>}
    {result.output.sections.map((section) => <details key={section.id} open={section.status !== "decoded"}>
      <summary>{section.title} · {statusLabels[section.status]}</summary>
      {section.error && <p className="warning-text"><code>{section.error.code}</code> · {section.error.message}</p>}
      {!!section.evidenceIds?.length && <p>来源证据：{section.evidenceIds.map((id) => <code key={id}>{id} </code>)}</p>}
      {section.data && <pre>{json(section.data)}</pre>}
    </details>)}
  </div>;
}

export function NetworkDecoderPanel({ workspace, flowId, online }: { workspace: string; flowId: string; online: boolean }) {
  const [catalog, setCatalog] = useState<NetworkDecoder[]>([]);
  const [choice, setChoice] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<{ value: NetworkFlowDecodeResult; name: string } | null>(null);
  const generation = useRef(0);
  useEffect(() => {
    const version = ++generation.current;
    setCatalog([]); setResult(null); setError(""); setBusy(false);
    if (!online) { setLoading(false); return; }
    setLoading(true);
    void call("network.decoders", workspace).then((decoders) => {
      if (generation.current === version) setCatalog(decoders);
    }).catch((failure) => {
      if (generation.current === version) setError(failure instanceof Error ? failure.message : "解码器目录读取失败");
    }).finally(() => {
      if (generation.current === version) setLoading(false);
    });
    return () => { generation.current++; };
  }, [workspace, flowId, online, refresh]);
  const selected = catalog.find((decoder) => choiceKey(decoder) === choice);
  async function decode() {
    if (!online || !selected?.enabled || selected.problem || busy) return;
    const version = generation.current;
    setBusy(true); setError(""); setResult(null);
    try {
      const value = await call("network.decodeFlow", workspace, {
        flowId, pluginId: selected.pluginId, pluginVersion: selected.pluginVersion, decoderId: selected.decoderId,
      });
      if (generation.current === version) setResult({ value, name: selected.pluginName });
    } catch (failure) {
      if (generation.current === version) setError(failure instanceof Error ? failure.message : "插件解码失败");
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  return <section className="details-card" aria-label="插件业务详情">
    <h3>插件业务详情</h3>
    <p className="muted">选择已安装插件的解码器。它会读取此工作区内该请求的完整已存证据，结果附带插件来源。</p>
    <label>解码器<select aria-label="选择业务解码器" disabled={!online || loading || busy} value={choice} onChange={(event) => { setChoice(event.target.value); setResult(null); setError(""); }}>
      <option value="">请选择解码器</option>
      {catalog.map((decoder) => <option key={choiceKey(decoder)} value={choiceKey(decoder)} disabled={!decoder.enabled || !!decoder.problem}>
        {decoder.pluginName} {decoder.pluginVersion} · {decoder.title}{!decoder.enabled ? "（已禁用）" : decoder.problem ? "（不可用）" : ""}
      </option>)}
    </select></label>
    <button disabled={!online || loading || busy} onClick={() => setRefresh((value) => value + 1)}>刷新解码器</button>
    <button disabled={!online || !selected?.enabled || !!selected.problem || busy} onClick={() => void decode()}>{busy ? "正在解码…" : "解码此请求"}</button>
    {!loading && !catalog.length && <p className="muted">尚无已安装并声明业务详情能力的解码器。</p>}
    {error && <p role="alert" className="warning-text">{error}。原始流量展示仍可使用。</p>}
    {result && <NetworkDecoderResult result={result.value} pluginName={result.name} />}
  </section>;
}
