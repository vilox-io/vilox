import { useEffect, useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { ModelSettings as ModelSettingsResult } from "../generated/protocol";
import { Button, Field, Input, Select, toast } from "../ui";

const REASONING = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];

export function ModelSettings() {
  const { online, workspace, setError } = useStudio();
  const [provider, setProvider] = useState("");
  const [baseUrl, setBaseUrl] = useState("");
  const [model, setModel] = useState("");
  const [reasoning, setReasoning] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [apiKeySet, setApiKeySet] = useState(false);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);

  function show(settings: ModelSettingsResult) {
    const bound = settings.bindings.generate;
    const connection = settings.connections.find(item => item.connectionId === bound) ?? settings.connections[0];
    setProvider(connection?.provider ?? "");
    setBaseUrl(connection?.endpoint ?? "");
    setModel(connection?.model ?? "");
    setReasoning(connection?.reasoningEffort ?? "");
    setApiKeySet(connection?.apiKeySet ?? false);
    setApiKey("");
  }

  useEffect(() => {
    setProvider("");
    setBaseUrl("");
    setModel("");
    setReasoning("");
    setApiKey("");
    setApiKeySet(false);
    if (!online || !workspace) return;
    let active = true;
    setLoading(true);
    void call("model.get", workspace, {}).then(value => {
      if (active) show(value as ModelSettingsResult);
    }).catch(reason => {
      if (active) setError(reason instanceof Error ? reason.message : String(reason));
    }).finally(() => {
      if (active) setLoading(false);
    });
    return () => { active = false; };
  }, [online, workspace]);

  async function save() {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      const params: Record<string, string> = {
        provider: provider.trim(),
        baseUrl: baseUrl.trim(),
        model: model.trim(),
        reasoning,
      };
      if (apiKey.trim()) params.apiKey = apiKey.trim();
      show(await call("model.set", workspace, params) as ModelSettingsResult);
      toast("模型设置已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  const busy = loading || saving;
  return (
    <section className="settings-section" aria-label="模型">
      <div className="settings-section-head">
        <div>
          <p className="settings-note">用于写用例和视觉断言；运行时不会调用模型。</p>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示模型设置。</p>
      ) : (
        <div className="settings-form">
          <Field label="Provider" hint="OpenAI 兼容服务填 openai，Claude 填 anthropic。">
            <Input value={provider} disabled={busy} placeholder="openai" onChange={event => setProvider(event.target.value)} />
          </Field>
          <Field label="服务地址" hint="例如 https://api.openai.com/v1 或本机网关地址。">
            <Input value={baseUrl} disabled={busy} placeholder="https://..." onChange={event => setBaseUrl(event.target.value)} />
          </Field>
          <Field label="Model" hint="直接填写模型名，例如 gpt-6.2-sol。">
            <Input value={model} disabled={busy} placeholder="模型名" onChange={event => setModel(event.target.value)} />
          </Field>
          <Field label="API Key" hint={apiKeySet ? "已保存。留空表示不修改。" : "保存在本机 Engine，不会回显。"}>
            <Input type="password" autoComplete="off" value={apiKey} disabled={busy} placeholder={apiKeySet ? "••••••••" : "sk-..."} onChange={event => setApiKey(event.target.value)} />
          </Field>
          <Field label="推理强度" hint="服务不支持时留空。">
            <Select value={reasoning} disabled={busy} onChange={event => setReasoning(event.target.value)}>
              <option value="">默认</option>
              {REASONING.map(value => <option key={value} value={value}>{value}</option>)}
            </Select>
          </Field>
          <div className="settings-actions">
            <Button variant="primary" disabled={busy || !model.trim() || !baseUrl.trim()} onClick={() => void save()}>
              {saving ? "..." : "保存"}
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
