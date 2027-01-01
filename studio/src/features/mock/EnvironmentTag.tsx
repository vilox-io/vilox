import { useEffect, useRef, useState } from "react";
import { ChevronDown, Globe2, Plus, Trash2 } from "lucide-react";
import { toast } from "../../ui";
import type { NetworkEnvironmentStatus } from "../../generated/protocol";
import { envGet, envSet } from "./rpc";

function visibleMessage(reason: unknown, fallback: string) {
  const raw = reason instanceof Error ? reason.message : fallback;
  return raw.replace(/workspace_[0-9a-z]{8,}/gi, "当前工作区");
}

export function EnvironmentTag({
  workspace,
  appName,
  online,
}: {
  workspace: string;
  appName: string;
  online: boolean;
}) {
  const [state, setState] = useState<NetworkEnvironmentStatus | null>(null);
  const [open, setOpen] = useState(false);
  const [pluginId, setPluginId] = useState("");
  const [environment, setEnvironment] = useState("");
  const [color, setColor] = useState("");
  const [overrides, setOverrides] = useState<Array<{ host: string; target: string }>>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const root = useRef<HTMLDivElement>(null);

  function resetDraft(value: NetworkEnvironmentStatus) {
    setPluginId(value.pluginId || value.options[0]?.pluginId || "");
    setEnvironment(value.environment || value.options[0]?.values[0] || "");
    setColor(value.color ?? "");
    setOverrides(Object.entries(value.overrides ?? {}).map(([host, target]) => ({ host, target })));
  }

  async function load() {
    if (!workspace || !online) return;
    try {
      const value = await envGet(workspace);
      setState(value);
      resetDraft(value);
      setError("");
    } catch (reason) {
      setError(visibleMessage(reason, "网络环境读取失败"));
    }
  }

  useEffect(() => {
    void load();
  }, [workspace, online]);

  useEffect(() => {
    if (!open) return;
    function pointerDown(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    }
    function escape(event: KeyboardEvent) {
      if (event.key === "Escape") setOpen(false);
    }
    document.addEventListener("pointerdown", pointerDown);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", pointerDown);
      document.removeEventListener("keydown", escape);
    };
  }, [open]);

  const plugin = state?.options.find((option) => option.pluginId === pluginId);
  const values = plugin?.values ?? [];
  const display = state?.environment
    ? `${state.environment.toUpperCase()}${state.color ? ` · 染色 ${state.color}` : ""}`
    : "网络环境";

  async function apply() {
    if (!pluginId || !environment || busy) return;
    setBusy(true);
    try {
      const hostOverrides: Record<string, string> = {};
      for (const row of overrides) {
        const host = row.host.trim();
        const target = row.target.trim();
        if (host && target) hostOverrides[host] = target;
      }
      const value = await envSet(workspace, environment, pluginId, color.trim(), hostOverrides);
      setState(value);
      setOpen(false);
      toast("网络环境已切换", "ok");
    } catch (reason) {
      toast(visibleMessage(reason, "网络环境切换失败"), "err");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="mock-env" ref={root}>
      <button
        type="button"
        className={"mock-env-tag" + (state?.environment ? " is-set" : "")}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => {
          if (!open && state) resetDraft(state);
          setOpen(!open);
        }}
      >
        <Globe2 size={14} strokeWidth={1.75} />
        <span>{display}</span>
        <ChevronDown size={13} strokeWidth={1.75} />
      </button>
      {open && (
        <div className="mock-env-popover" role="dialog" aria-label={`${appName || "工作区"}的网络环境`}>
          <header>
            <strong>网络环境</strong>
            <span>{appName ? `工作区「${appName}」· ` : ""}切换后热生效到正在抓包的设备</span>
          </header>
          {error ? (
            <p className="mock-inline-error">{error}</p>
          ) : state ? (
            state.options.length ? (
              <>
                <label className="mock-field">
                  <span>插件</span>
                  <select
                    value={pluginId}
                    onChange={(event) => {
                      const next = event.target.value;
                      setPluginId(next);
                      const option = state.options.find((item) => item.pluginId === next);
                      setEnvironment(option?.values[0] ?? "");
                    }}
                  >
                    {state.options.map((option) => (
                      <option key={option.pluginId} value={option.pluginId}>
                        {option.pluginId}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="mock-field">
                  <span>环境</span>
                  <select value={environment} onChange={(event) => setEnvironment(event.target.value)}>
                    {values.map((value) => (
                      <option key={value} value={value}>
                        {value.toUpperCase()}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="mock-field">
                  <span>染色</span>
                  <input
                    value={color}
                    placeholder="例如 ad-test"
                    onChange={(event) => setColor(event.target.value)}
                  />
                </label>
                <div className="mock-env-overrides">
                  <div className="mock-env-override-head">
                    <strong>Host 覆盖</strong>
                    <button
                      type="button"
                      className="mock-text-button"
                      onClick={() => setOverrides((rows) => [...rows, { host: "", target: "" }])}
                    >
                      <Plus size={13} strokeWidth={1.75} />
                      添加
                    </button>
                  </div>
                  {overrides.map((row, index) => (
                    <div className="mock-env-override-row" key={index}>
                      <input
                        aria-label={`Host 覆盖 ${index + 1} 的域名`}
                        placeholder="api.example.com"
                        value={row.host}
                        onChange={(event) =>
                          setOverrides((rows) =>
                            rows.map((item, itemIndex) =>
                              itemIndex === index ? { ...item, host: event.target.value } : item,
                            ),
                          )
                        }
                      />
                      <input
                        aria-label={`Host 覆盖 ${index + 1} 的目标地址`}
                        placeholder="10.0.0.8"
                        value={row.target}
                        onChange={(event) =>
                          setOverrides((rows) =>
                            rows.map((item, itemIndex) =>
                              itemIndex === index ? { ...item, target: event.target.value } : item,
                            ),
                          )
                        }
                      />
                      <button
                        type="button"
                        className="mock-icon-button"
                        aria-label="删除 Host 覆盖"
                        onClick={() => setOverrides((rows) => rows.filter((_, itemIndex) => itemIndex !== index))}
                      >
                        <Trash2 size={13} strokeWidth={1.75} />
                      </button>
                    </div>
                  ))}
                  {!overrides.length && <p className="mock-env-empty">没有覆盖,使用环境默认 hosts。</p>}
                </div>
                {state.suggestedCaptureHosts.length > 0 && (
                  <p className="mock-env-hosts">
                    建议抓包域名:{state.suggestedCaptureHosts.slice(0, 3).join("、")}
                    {state.suggestedCaptureHosts.length > 3
                      ? ` 等 ${state.suggestedCaptureHosts.length} 个`
                      : ""}
                  </p>
                )}
                <footer>
                  <button
                    type="button"
                    className="mock-primary-button"
                    disabled={busy || !pluginId || !environment}
                    onClick={() => void apply()}
                  >
                    {busy ? "应用中..." : "应用"}
                  </button>
                </footer>
              </>
            ) : (
              <p className="mock-env-empty">已安装的插件没有提供可切换的环境。</p>
            )
          ) : (
            <p className="mock-env-loading">读取中...</p>
          )}
        </div>
      )}
    </div>
  );
}
