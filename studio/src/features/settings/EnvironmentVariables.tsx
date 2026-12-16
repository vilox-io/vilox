import { useEffect, useMemo, useState } from "react";
import { Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { EnvVarValues } from "../../generated/protocol";
import { Badge, Button, EmptyState, Field, Input, Select, Switch, toast } from "../../ui";

const KEY_PATTERN = /^[A-Za-z_][A-Za-z0-9_]*$/;
const RESERVED = new Set(["http_proxy", "https_proxy", "all_proxy", "no_proxy", "node_options", "node_path", "node_icu_data", "node_extra_ca_certs", "node_compile_cache", "ld_preload", "ld_library_path", "ld_audit", "openssl_conf", "openssl_modules", "openssl_engines"]);

function keyProblem(value: string) {
  const key = value.trim();
  if (!key) return "";
  if (!KEY_PATTERN.test(key)) return "key 只能包含字母、数字和下划线，且不能以数字开头。";
  const lower = key.toLowerCase();
  if (lower.startsWith("vilox_") || RESERVED.has(lower) || lower.startsWith("dyld_") || lower.startsWith("esbuild_")) {
    return "这个名称由 Vilox 或运行时保留，不能作为用户环境变量。";
  }
  return "";
}

interface VariableRow {
  key: string;
  secret: boolean;
  length?: number;
  updatedAt?: string;
}

export function EnvironmentVariables() {
  const { workspace } = useStudio();
  return <ApplicationVariables key={workspace} />;
}

function ApplicationVariables() {
  const { online, workspace, workspaces, chooseWorkspace, setError } = useStudio();
  const [values, setValues] = useState<Record<string, { secret: boolean; length?: number; updatedAt?: string }>>({});
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [secret, setSecret] = useState(true);
  const [editing, setEditing] = useState(false);

  const rows = useMemo<VariableRow[]>(() => Object.entries(values)
    .map(([name, item]) => ({ key: name, secret: item.secret, length: item.length, updatedAt: item.updatedAt }))
    .sort((left, right) => left.key.localeCompare(right.key)), [values]);
  const problem = keyProblem(key);

  function show(result: EnvVarValues) {
    const next: Record<string, { secret: boolean; length?: number; updatedAt?: string }> = {};
    for (const [name, item] of Object.entries(result.values ?? {})) {
      if (item.set) next[name] = { secret: item.secret, length: item.length, updatedAt: item.updatedAt };
    }
    setValues(next);
  }

  async function read() {
    if (!online || !workspace) return;
    setLoading(true);
    setError("");
    try {
      show(await call("env.vars.get", workspace, {}));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setValues({});
    setKey("");
    setValue("");
    setEditing(false);
    if (online && workspace) void read();
  }, [online, workspace]);

  async function save() {
    if (!workspace || problem || !key.trim()) return;
    setSaving(true);
    setError("");
    try {
      const name = key.trim();
      show(await call("env.vars.set", workspace, { values: { [name]: { value, secret } } }));
      setKey("");
      setValue("");
      setSecret(true);
      setEditing(false);
      toast("环境变量已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  async function remove(name: string) {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      show(await call("env.vars.set", workspace, { remove: [name] }));
      toast("环境变量已删除", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  function edit(row: VariableRow) {
    setKey(row.key);
    setValue("");
    setSecret(row.secret);
    setEditing(true);
  }

  return (
    <>
      <section className="settings-section" aria-label="环境变量">
        <div className="settings-section-head">
          <div>
            <h3>环境变量</h3>
            <p className="settings-note">应用的用例和 vilox exec 可读取这些变量。插件只接收已声明的变量。</p>
          </div>
          <div className="settings-actions">
            <Select
              aria-label="环境变量所属应用"
              value={workspace}
              disabled={!online || saving || editing || !workspaces.length}
              onChange={event => chooseWorkspace(event.target.value)}
            >
              {workspaces.map(app => (
                <option key={app.workspaceId} value={app.workspaceId}>
                  {workspaces.some(other => other.name === app.name && other.workspaceId !== app.workspaceId)
                    ? `${app.name} · ${app.root}`
                    : app.name}
                </option>
              ))}
            </Select>
            <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || !workspace || saving || loading} onClick={() => void read()}>
              刷新
            </Button>
            <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online || !workspace} onClick={() => setEditing(true)}>
              新增变量
            </Button>
          </div>
        </div>
        {!online ? (
          <p className="settings-offline-note">连接引擎后配置环境变量。</p>
        ) : (
          <>
            {rows.length ? (
              <div className="envvar-list">
                {rows.map(row => (
                  <div className="envvar-row" key={row.key}>
                    <div className="envvar-key">
                      <code>{row.key}</code>
                      {row.secret ? <Badge tone="warn">secret</Badge> : <Badge tone="muted">普通</Badge>}
                    </div>
                    <div className="envvar-value" aria-label="已脱敏值">••••••••</div>
                    <div className="envvar-meta">
                      {row.length !== undefined && <span>{row.length} 字节</span>}
                      {row.updatedAt && <span>{new Date(row.updatedAt).toLocaleString("zh-CN")}</span>}
                    </div>
                    <div className="envvar-actions">
                      <Button
                        variant="ghost"
                        size="sm"
                        icon={<Pencil size={15} strokeWidth={1.75} />}
                        disabled={saving}
                        onClick={() => edit(row)}
                      >
                        修改
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        icon={<Trash2 size={15} strokeWidth={1.75} />}
                        disabled={saving}
                        onClick={() => void remove(row.key)}
                      >
                        删除
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <EmptyState title="还没有环境变量" description="添加后，下次运行该应用的用例时生效。" />
            )}
            {editing && (
              <div className="settings-form envvar-editor">
                <Field label="Key" hint="例如 API_HOST；VILOX_、代理和 Node/loader 覆盖变量不可用。" error={problem || undefined}>
                  <Input value={key} disabled={saving} placeholder="API_HOST" autoComplete="off" onChange={event => setKey(event.target.value)} />
                </Field>
                <Field label="Value" hint="保存后不回显；编辑同名 key 会覆盖旧值。">
                  <Input value={value} disabled={saving} type={secret ? "password" : "text"} autoComplete="off" placeholder="输入值" onChange={event => setValue(event.target.value)} />
                </Field>
                <div className="envvar-secret">
                  <Switch checked={secret} onChange={setSecret} label="按 secret 保存" />
                </div>
                <div className="settings-actions">
                  <Button variant="primary" disabled={saving || !key.trim() || Boolean(problem)} onClick={() => void save()}>
                    {saving ? "..." : "保存"}
                  </Button>
                  <Button variant="secondary" disabled={saving} onClick={() => { setEditing(false); setKey(""); setValue(""); }}>
                    取消
                  </Button>
                </div>
              </div>
            )}
          </>
        )}
      </section>
    </>
  );
}
