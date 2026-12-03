import { useEffect, useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { ModelView } from "../studio-state";
import { Button, Field, Input, Select, toast } from "../ui";

const REASONING = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];

export function ModelSettings() {
  const { online, workspace, setError } = useStudio();
  const [provider, setProvider] = useState("");
  const [model, setModel] = useState("");
  const [reasoning, setReasoning] = useState("");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setProvider("");
    setModel("");
    setReasoning("");
    if (!online || !workspace) return;
    let active = true;
    setLoading(true);
    void call("model.get", workspace, {}).then(value => {
      if (!active) return;
      const settings = value as unknown as ModelView;
      setProvider(settings.provider ?? "");
      setModel(settings.model ?? "");
      setReasoning(settings.reasoning ?? "");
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
      await call("model.set", workspace, {
        provider: provider.trim(),
        model: model.trim(),
        reasoning,
      });
      toast("模型设置已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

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
          <Field label="Provider" hint="OpenAI 兼容服务或 anthropic。">
            <Input
              value={provider}
              disabled={loading || saving}
              placeholder="openai"
              onChange={event => setProvider(event.target.value)}
            />
          </Field>
          <Field label="Model" hint="直接填写模型名，例如 gpt-6.2-sol。">
            <Input
              value={model}
              disabled={loading || saving}
              placeholder="模型名"
              onChange={event => setModel(event.target.value)}
            />
          </Field>
          <Field label="推理强度" hint="服务不支持时留空。">
            <Select
              value={reasoning}
              disabled={loading || saving}
              onChange={event => setReasoning(event.target.value)}
            >
              <option value="">默认</option>
              {REASONING.map(value => <option key={value} value={value}>{value}</option>)}
            </Select>
          </Field>
          <div className="settings-actions">
            <Button
              variant="primary"
              disabled={loading || saving || !model.trim()}
              onClick={() => void save()}
            >
              {saving ? "..." : "保存"}
            </Button>
            <span className="settings-note">任务计划和用例生成使用这里的模型。</span>
          </div>
        </div>
      )}
    </section>
  );
}
