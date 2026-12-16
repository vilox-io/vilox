import { useEffect, useRef, useState, type FormEvent } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import type { PluginSettings, PluginSettingValue } from "../../generated/protocol";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, toast } from "../../ui";

function statusFromSettings(
  fields: NonNullable<PluginView["settings"]>,
  values: PluginSettingValue[],
) {
  const secretKeys = new Set(
    fields.filter((field) => field.secret).map((field) => field.key),
  );
  return Object.fromEntries(values.map((item) => [
    item.key,
    {
      key: item.key,
      set: item.set,
      value: secretKeys.has(item.key) ? undefined : item.value,
    },
  ]));
}

export function PluginConfig({
  plugin,
  workspace,
  onSaved,
}: {
  plugin: PluginView;
  workspace: string;
  onSaved?: (settings: PluginSettings) => void;
}) {
  const fields = plugin.settings ?? [];
  const [status, setStatus] = useState<Record<string, PluginSettingValue>>({});
  const [values, setValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestSeq = useRef(0);

  async function refresh() {
    if (!workspace || !fields.length) return;
    const request = ++requestSeq.current;
    setError("");
    try {
      const result = await call("plugin.settings.get", workspace, {
        pluginId: plugin.id,
      });
      if (request !== requestSeq.current) return;
      setStatus(statusFromSettings(fields, result.values));
    } catch (reason) {
      if (request === requestSeq.current) {
        setError(reason instanceof Error ? reason.message : String(reason));
      }
    }
  }

  useEffect(() => {
    requestSeq.current++;
    setError("");
    setStatus({});
    setValues({});
    if (workspace && fields.length) void refresh();
    return () => {
      requestSeq.current++;
    };
  }, [workspace, plugin.id, plugin.version]);

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!workspace) return;
    const input = Object.fromEntries(fields
      .filter(field => values[field.key]?.length)
      .map(field => [field.key, values[field.key]]));
    if (!Object.keys(input).length) return;
    const request = ++requestSeq.current;
    setBusy(true);
    setError("");
    try {
      const result = await call("plugin.settings.set", workspace, {
        pluginId: plugin.id,
        values: input,
      });
      if (request !== requestSeq.current) return;
      setStatus(statusFromSettings(fields, result.values));
      setValues({});
      toast("插件配置已保存", "ok");
      onSaved?.(result);
    } catch (reason) {
      if (request === requestSeq.current) {
        setError(reason instanceof Error ? reason.message : String(reason));
      }
    } finally {
      if (request === requestSeq.current) setBusy(false);
    }
  }

  if (!workspace || !fields.length) return null;

  return (
    <section aria-label="插件配置" className="plugin-config">
      <div className="plugin-config-head">
        <p className="plugin-config-note">
          配置由 Engine 写入插件声明的私有文件，不依赖 shell 环境变量。
          {plugin.settingsPath && <> <code>{plugin.settingsPath}</code> · 0600</>}
        </p>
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
      <form className="settings-form plugin-config-form" onSubmit={event => void save(event)}>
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
        <div className="plugin-config-actions">
          <p className="plugin-config-note">留空的字段保持不变；密钥只显示是否已设置。</p>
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
