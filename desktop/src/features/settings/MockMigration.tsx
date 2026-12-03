import { useEffect, useMemo, useState } from "react";
import { Badge, Button, Skeleton, toast } from "../../ui";
import {
  listPlugins,
  migrateMock,
  type JSONSchema,
  type MockMigrationResult,
  type PluginMigration,
  type PluginWithMigrations,
} from "./rpc";

type MigrationOption = { plugin: PluginWithMigrations; migration: PluginMigration };

function migrationKey(option: MigrationOption) {
  return option.plugin.id + ":" + option.migration.id;
}

function defaultValue(schema: JSONSchema) {
  if (schema.default !== undefined) return schema.default;
  if (schema.enum?.length) return schema.enum[0];
  if (schema.type === "boolean") return false;
  return "";
}

export function MockMigration({ workspace, online }: { workspace: string; online: boolean }) {
  const [plugins, setPlugins] = useState<PluginWithMigrations[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [selectedKey, setSelectedKey] = useState("");
  const [input, setInput] = useState<Record<string, unknown>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<MockMigrationResult | null>(null);

  const options = useMemo(() => plugins
    .filter(plugin => plugin.enabled)
    .flatMap(plugin => (plugin.migrations ?? []).map(migration => ({ plugin, migration }))), [plugins]);
  const selected = options.find(option => migrationKey(option) === selectedKey);

  useEffect(() => {
    if (!online) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setLoadError("");
    void listPlugins().then(next => {
      setPlugins(next);
      const first = next.filter(plugin => plugin.enabled).flatMap(plugin =>
        (plugin.migrations ?? []).map(migration => ({ plugin, migration })))[0];
      setSelectedKey(first ? migrationKey(first) : "");
    }).catch(reason => {
      setLoadError(reason instanceof Error ? reason.message : "插件读取失败。");
    }).finally(() => setLoading(false));
  }, [online]);

  useEffect(() => {
    setResult(null);
    setError("");
    if (!selected) {
      setInput({});
      return;
    }
    setInput(Object.fromEntries(Object.entries(selected.migration.input.properties ?? {})
      .map(([name, schema]) => [name, defaultValue(schema)])));
  }, [selectedKey]);

  const properties = selected?.migration.input.properties ?? {};
  const required = new Set(selected?.migration.input.required ?? []);

  async function submit() {
    if (!selected || busy) return;
    setBusy(true);
    setError("");
    try {
      const next = await migrateMock(workspace, {
        pluginId: selected.plugin.id,
        migrationId: selected.migration.id,
        input,
      });
      setResult(next);
      toast(`已导入 ${next.imported.rules} 条规则`, "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "Mock 导入失败。");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="settings-section mock-migration" aria-labelledby="settings-mock-import">
      <div className="settings-section-head">
        <div>
          <h3 id="settings-mock-import">导入 Mock</h3>
          <p className="settings-note">一次性导入现有规则；不会与来源保持同步。</p>
        </div>
      </div>
      {!online && <p className="settings-note">引擎连接后可导入 Mock。</p>}
      {online && loading && <Skeleton lines={3} />}
      {online && !loading && loadError && <p className="settings-error" role="alert">{loadError}</p>}
      {online && !loading && !loadError && !options.length && <p className="settings-note">插件没有提供 Mock 导入方式。</p>}
      {online && !loading && options.length > 0 && <div className="mock-migration-form">
        <div className="settings-field">
          <label htmlFor="mock-migration-kind">导入方式</label>
          <select id="mock-migration-kind" value={selectedKey} onChange={event => setSelectedKey(event.target.value)}>
            {options.map(option => <option value={migrationKey(option)} key={migrationKey(option)}>
              {option.plugin.name} · {option.migration.name}
            </option>)}
          </select>
        </div>
        {selected && <p className="settings-note">{selected.plugin.name} / {selected.migration.command}</p>}
        {Object.entries(properties).map(([name, schema]) => {
          const id = "mock-migration-" + name;
          const label = schema.title || name;
          const value = input[name];
          return <div className="settings-field" key={name}>
            {schema.type === "boolean"
              ? <span className="settings-field-label">{label}{required.has(name) ? " *" : ""}</span>
              : <label htmlFor={id}>{label}{required.has(name) ? " *" : ""}</label>}
            {schema.enum
              ? <select id={id} value={String(value ?? "")} onChange={event =>
                setInput(current => ({ ...current, [name]: event.target.value }))}>
                {schema.enum.map(item => <option value={String(item)} key={String(item)}>{String(item)}</option>)}
              </select>
              : schema.type === "boolean"
                ? <label className="settings-check" htmlFor={id}>
                  <input
                    id={id}
                    type="checkbox"
                    checked={!!value}
                    onChange={event => setInput(current => ({ ...current, [name]: event.target.checked }))}
                  />
                  <span>{schema.description || "启用"}</span>
                </label>
                : <input
                  id={id}
                  value={String(value ?? "")}
                  placeholder={schema.description || ""}
                  onChange={event => setInput(current => ({ ...current, [name]: event.target.value }))}
                />}
            {schema.description && schema.type !== "boolean" && <span className="settings-note">{schema.description}</span>}
          </div>;
        })}
        {error && <p className="settings-error" role="alert">{error}</p>}
        <div className="settings-actions">
          <Button
            size="sm"
            variant="primary"
            disabled={busy || !selected || [...required].some(name => input[name] === "" || input[name] === undefined)}
            onClick={() => void submit()}
          >{busy ? "导入中…" : "开始导入"}</Button>
          <span className="settings-note">导入后可继续在抓包页修改规则。</span>
        </div>
      </div>}
      {result && <div className="mock-import-result" aria-label="导入结果">
        <div className="mock-import-stats">
          <div><span>规则</span><strong>{result.imported.rules}</strong></div>
          <div><span>响应</span><strong>{result.imported.responses}</strong></div>
          <div><span>场景</span><strong>{result.imported.scenes}</strong></div>
        </div>
        <div className="mock-import-skipped">
          <div className="mock-import-skipped-head">
            <strong>跳过</strong>
            <Badge tone={result.skipped.length ? "warn" : "muted"}>{result.skipped.length}</Badge>
          </div>
          {result.skipped.length
            ? <ul>{result.skipped.map((item, index) =>
              <li key={item.name + index}><span>{item.name}</span><small>{item.reason}</small></li>)}</ul>
            : <p className="settings-note">没有跳过项。</p>}
        </div>
      </div>}
    </section>
  );
}
