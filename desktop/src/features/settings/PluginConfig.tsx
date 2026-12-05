import { useEffect, useState, type FormEvent } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import type { PluginSettings, PluginSettingValue } from "../../generated/protocol";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, toast } from "../../ui";

export function PluginConfig({ plugin }: { plugin: PluginView }) {
  const fields = plugin.settings ?? [];
  const [status, setStatus] = useState<Record<string, PluginSettingValue>>({});
  const [values, setValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function refresh() {
    if (!fields.length) return;
    setError("");
    try {
      const result = await call("plugin.settings.get", "", { pluginId: plugin.id }) as PluginSettings;
      setStatus(Object.fromEntries(result.values.map(item => [item.key, item])));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }

  useEffect(() => {
    setError("");
    setStatus({});
    setValues({});
    if (fields.length) void refresh();
  }, [plugin.id, plugin.version]);

  async function save(event: FormEvent) {
    event.preventDefault();
    const input = Object.fromEntries(fields
      .filter(field => values[field.key]?.length)
      .map(field => [field.key, values[field.key]]));
    if (!Object.keys(input).length) return;
    setBusy(true);
    setError("");
    try {
      const result = await call("plugin.settings.set", "", {
        pluginId: plugin.id,
        values: input,
      }) as PluginSettings;
      setStatus(Object.fromEntries(result.values.map(item => [item.key, item])));
      setValues({});
      toast("插件配置已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  if (!fields.length) return null;

  return (
    <section
      aria-label="插件配置"
      style={{ display: "grid", gap: "var(--s2)", paddingTop: "var(--s2)", borderTop: "1px solid var(--border)" }}
    >
      <div className="settings-actions">
        <div>
          <p className="settings-note">配置由 Engine 写入插件声明的私有文件，不依赖 shell 环境变量。</p>
          {plugin.settingsPath && <p className="settings-note"><code>{plugin.settingsPath}</code> · 0600</p>}
        </div>
        <Button
          variant="ghost"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={busy}
          onClick={() => void refresh()}
        >
          刷新
        </Button>
      </div>
      <form className="form-stack" onSubmit={event => void save(event)}>
        {fields.map(field => (
          <Field
            key={field.key}
            label={<span>{field.label} <Badge tone={status[field.key]?.set ? "ok" : "muted"}>{status[field.key]?.set ? "已设置" : "未设置"}</Badge></span>}
            hint={field.hint}
          >
            <Input
              type={field.secret ? "password" : "text"}
              autoComplete={field.secret ? "new-password" : "off"}
              value={values[field.key] ?? (field.secret ? "" : status[field.key]?.value ?? "")}
              placeholder={status[field.key]?.set ? "已设置；输入新值可替换" : "未设置"}
              onChange={event => setValues(current => ({ ...current, [field.key]: event.target.value }))}
            />
          </Field>
        ))}
        {error && <Banner tone="err">{error}</Banner>}
        <div className="settings-actions">
          <p className="settings-note">留空的字段保持不变；密钥只显示是否已设置。</p>
          <Button
            variant="primary"
            type="submit"
            disabled={busy || !fields.some(field => values[field.key]?.length)}
          >
            {busy ? "..." : "保存"}
          </Button>
        </div>
      </form>
    </section>
  );
}
