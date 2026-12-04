import { useEffect, useState, type FormEvent } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import type { PluginView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, toast } from "../../ui";

interface ConfigStatus {
  fawkesToken: boolean;
  fawkesUser: boolean;
  zhiliaoKey: boolean;
}

const FIELDS: Array<{ key: keyof ConfigStatus; label: string; hint: string }> = [
  { key: "fawkesToken", label: "Fawkes token", hint: "Fawkes MCP 访问 token" },
  { key: "fawkesUser", label: "Fawkes 用户", hint: "Fawkes MCP 用户标识" },
  { key: "zhiliaoKey", label: "知了 key", hint: "知了知识库 API key" },
];

export function PluginConfig({ plugin }: { plugin: PluginView }) {
  const [status, setStatus] = useState<ConfigStatus>({ fawkesToken: false, fawkesUser: false, zhiliaoKey: false });
  const [values, setValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const canConfigure = (plugin.family?.id === "bilibili" || plugin.id === "vilox-bilibili")
    && Boolean(plugin.actions?.some(action => action.id === "config-set"));

  async function refresh() {
    if (!canConfigure) return;
    setError("");
    try {
      setStatus(await call("plugin.call", "", {
        pluginId: plugin.id,
        action: "config-get",
        input: {},
      }) as unknown as ConfigStatus);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }

  useEffect(() => {
    setError("");
    if (plugin.enabled) void refresh();
  }, [plugin.id, plugin.enabled, plugin.version]);

  async function save(event: FormEvent) {
    event.preventDefault();
    const input = Object.fromEntries(FIELDS
      .filter(field => values[field.key]?.length)
      .map(field => [field.key, values[field.key]]));
    if (!Object.keys(input).length) return;
    setBusy(true);
    setError("");
    try {
      setStatus(await call("plugin.call", "", {
        pluginId: plugin.id,
        action: "config-set",
        input,
      }) as unknown as ConfigStatus);
      setValues({});
      toast("B 站凭据已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  }

  if (!canConfigure) return null;

  return (
    <section
      aria-label="B 站插件凭据"
      style={{ display: "grid", gap: "var(--s2)", paddingTop: "var(--s2)", borderTop: "1px solid var(--border)" }}
    >
      <div className="settings-actions">
        <div>
          <p className="settings-note">Studio 启动的 Engine 从本机私有配置读取凭据，不依赖 shell 环境变量。</p>
          <p className="settings-note"><code>~/.vilox/bilibili/config.json</code> · 0600</p>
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
        {FIELDS.map(field => (
          <Field
            key={field.key}
            label={<span>{field.label} <Badge tone={status[field.key] ? "ok" : "muted"}>{status[field.key] ? "已设置" : "未设置"}</Badge></span>}
            hint={field.hint}
          >
            <Input
              type="password"
              autoComplete="new-password"
              value={values[field.key] ?? ""}
              placeholder={status[field.key] ? "已设置；输入新值可替换" : "未设置"}
              onChange={event => setValues(current => ({ ...current, [field.key]: event.target.value }))}
            />
          </Field>
        ))}
        {error && <Banner tone="err">{error}</Banner>}
        <div className="settings-actions">
          <p className="settings-note">留空的字段保持不变；保存后只显示是否已设置。</p>
          <Button
            variant="primary"
            type="submit"
            disabled={busy || !FIELDS.some(field => values[field.key]?.length)}
          >
            {busy ? "..." : "保存"}
          </Button>
        </div>
      </form>
    </section>
  );
}
