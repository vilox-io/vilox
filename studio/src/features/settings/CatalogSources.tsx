import { useEffect, useState } from "react";
import { Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { CatalogSourceInfo } from "../../generated/protocol";
import { Badge, Button, EmptyState, Field, Input, Select, toast } from "../../ui";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

const KIND_LABEL: Record<string, string> = {
  plugin: "插件",
  case: "用例",
  resource: "资源",
};

const PUBLISH_LABEL: Record<string, string> = {
  gitlab: "GitLab 直推",
  "gitlab-mr": "GitLab MR",
};

interface SourceForm {
  sourceId: string;
  kind: "plugin" | "case" | "resource";
  repository: string;
  ref: string;
  name: string;
  directory: string;
  publish: "" | "gitlab" | "gitlab-mr";
}

const EMPTY_FORM: SourceForm = {
  sourceId: "",
  kind: "case",
  repository: "",
  ref: "main",
  name: "",
  directory: "",
  publish: "",
};

/* 目录源:插件、用例、资源市场背后的 Git 仓库。开源默认没有任何源——市场页
   空不是故障,在这里把团队的 Git 仓配进来即可。用例中心还需要把当前工作区
   绑定到一个 kind=case 的源,才能浏览、安装和发布用例。 */
export function CatalogSources() {
  const { online, workspace, setError } = useStudio();
  const [sources, setSources] = useState<CatalogSourceInfo[]>([]);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState<SourceForm>(EMPTY_FORM);
  const [editingId, setEditingId] = useState("");
  const [caseBinding, setCaseBinding] = useState("");

  const caseSources = sources.filter(source => source.kind === "case" && !source.error);

  async function read() {
    if (!online) return;
    setLoading(true);
    setError("");
    try {
      setSources(await call("catalog.sources", "", {}) as CatalogSourceInfo[]);
      if (workspace) {
        const binding = await call("catalog.caseSource.get", workspace, {}) as { sourceId: string };
        setCaseBinding(binding.sourceId);
      } else {
        setCaseBinding("");
      }
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (online) void read();
  }, [online, workspace]);

  function update(patch: Partial<SourceForm>) {
    setForm(current => ({ ...current, ...patch }));
  }

  function startAdd() {
    setForm(EMPTY_FORM);
    setEditingId("");
    setEditing(true);
  }

  function startEdit(source: CatalogSourceInfo) {
    setForm({
      sourceId: source.sourceId,
      kind: source.kind,
      repository: source.repository,
      ref: source.ref,
      name: source.name,
      directory: source.directory ?? "",
      publish: source.publish ?? "",
    });
    setEditingId(source.sourceId);
    setEditing(true);
  }

  async function save() {
    setSaving(true);
    setError("");
    try {
      await call("catalog.source.add", "", {
        sourceId: form.sourceId.trim(),
        kind: form.kind,
        repository: form.repository.trim(),
        ref: form.ref.trim(),
        name: form.name.trim(),
        directory: form.directory.trim(),
        ...(form.publish ? { publish: form.publish } : {}),
      });
      toast(editingId ? "目录源已更新" : "目录源已添加", "ok");
      setEditing(false);
      setForm(EMPTY_FORM);
      setEditingId("");
      await read();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSaving(false);
    }
  }

  async function remove(source: CatalogSourceInfo) {
    setSaving(true);
    setError("");
    try {
      await call("catalog.source.remove", "", { sourceId: source.sourceId });
      toast("目录源已删除", "ok");
      await read();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSaving(false);
    }
  }

  async function bindCaseSource(sourceId: string) {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      await call("catalog.caseSource.set", workspace, { sourceId });
      setCaseBinding(sourceId);
      toast(sourceId ? "用例中心已绑定" : "用例中心已解绑", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSaving(false);
    }
  }

  const canSave = Boolean(
    form.sourceId.trim() && form.repository.trim() && form.ref.trim(),
  );

  return (
    <section className="settings-section" aria-label="目录源">
      <div className="settings-section-head">
        <div>
          <h3>目录源</h3>
          <p className="settings-note">插件、用例、资源市场背后的 Git 仓库。默认没有任何源,把团队的仓配进来后市场页才有内容。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online} onClick={startAdd}>
            添加源
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后配置目录源。</p>
      ) : (
        <div className="settings-stack">
          {workspace && (
            <div className="settings-group">
              <span className="settings-group-label">用例中心绑定</span>
              <div className="settings-card">
                <div className="settings-row">
                  <div className="settings-row-copy">
                    <span className="settings-row-title">当前工作区的用例源</span>
                    <span className="settings-row-note">用例中心浏览、安装、发布都走绑定的这个 kind=用例 的源。</span>
                  </div>
                  <Select
                    value={caseBinding}
                    disabled={saving || !caseSources.length}
                    onChange={event => void bindCaseSource(event.target.value)}
                    aria-label="用例源绑定"
                  >
                    <option value="">未绑定</option>
                    {caseSources.map(source => (
                      <option key={source.sourceId} value={source.sourceId}>
                        {source.name} · {source.repository}
                      </option>
                    ))}
                  </Select>
                </div>
                {!caseSources.length && (
                  <div className="settings-row settings-row--note">
                    <span className="settings-row-note">先添加一个 kind 为用例的目录源,才能绑定。</span>
                  </div>
                )}
              </div>
            </div>
          )}

          <div className="settings-group">
            <span className="settings-group-label">已配置的源</span>
            {sources.length ? (
              <div className="settings-card catalog-source-list">
                {sources.map(source => (
                  <div className="settings-row catalog-source-row" key={source.sourceId}>
                    <div className="settings-row-copy">
                      <span className="settings-row-title">
                        {source.name}
                        <Badge tone="muted">{KIND_LABEL[source.kind] ?? source.kind}</Badge>
                        {source.publish && <Badge tone="info">{PUBLISH_LABEL[source.publish] ?? source.publish}</Badge>}
                        {source.error ? (
                          <Badge tone="err">不可达</Badge>
                        ) : source.problems?.length ? (
                          <Badge tone="warn">{source.problems.length} 个条目异常</Badge>
                        ) : (
                          <Badge tone="ok">已同步</Badge>
                        )}
                      </span>
                      <code className="settings-row-path">{source.repository}#{source.ref}</code>
                      {source.error && <span className="settings-row-note catalog-source-error">{source.error}</span>}
                      {source.problems?.map(problem => (
                        <span className="settings-row-note catalog-source-error" key={problem.path + problem.problem}>
                          <code>{problem.path}</code> · {problem.problem}
                        </span>
                      ))}
                    </div>
                    <div className="envvar-actions">
                      <Button variant="ghost" size="sm" icon={<Pencil size={15} strokeWidth={1.75} />} disabled={saving} onClick={() => startEdit(source)}>
                        编辑
                      </Button>
                      <Button variant="ghost" size="sm" icon={<Trash2 size={15} strokeWidth={1.75} />} disabled={saving} onClick={() => void remove(source)}>
                        删除
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              <EmptyState
                title="还没有目录源"
                description="开源版默认不带任何市场源。添加一个 Git 仓库(指向包含插件、用例或资源目录的仓),对应的市场页就会有内容;这不是故障。"
              />
            )}
          </div>

          {editing && (
            <div className="settings-group">
              <span className="settings-group-label">{editingId ? "编辑源" : "添加源"}</span>
              <div className="settings-form envvar-editor">
                <Field label="源 ID" hint="稳定标识符,小写字母数字;重复使用同一个 ID 会覆盖该源的配置。">
                  <Input value={form.sourceId} disabled={saving} placeholder="example-cases" autoComplete="off" onChange={event => update({ sourceId: event.target.value })} />
                </Field>
                <Field label="类型" hint="这个仓目录里装的是哪一类条目。">
                  <Select value={form.kind} disabled={saving} onChange={event => update({ kind: event.target.value as SourceForm["kind"] })} aria-label="源类型">
                    <option value="case">用例</option>
                    <option value="plugin">插件</option>
                    <option value="resource">资源</option>
                  </Select>
                </Field>
                <Field label="仓库" hint="Git 仓库 URL(https/ssh)或本地路径。">
                  <Input value={form.repository} disabled={saving} placeholder="https://git.example.com/team/example-cases.git" autoComplete="off" onChange={event => update({ repository: event.target.value })} />
                </Field>
                <Field label="分支" hint="跟踪的分支或 ref。">
                  <Input value={form.ref} disabled={saving} placeholder="main" autoComplete="off" onChange={event => update({ ref: event.target.value })} />
                </Field>
                <Field label="显示名" hint="可选,默认用源 ID。">
                  <Input value={form.name} disabled={saving} placeholder="团队用例库" autoComplete="off" onChange={event => update({ name: event.target.value })} />
                </Field>
                <Field label="目录" hint="仓内条目的目录;留空按类型用默认 plugins/cases/assets。">
                  <Input value={form.directory} disabled={saving} placeholder="cases" autoComplete="off" onChange={event => update({ directory: event.target.value })} />
                </Field>
                <Field label="发布方式" hint="只读源留空;允许发布选 GitLab 直推或始终走 MR。">
                  <Select value={form.publish} disabled={saving} onChange={event => update({ publish: event.target.value as SourceForm["publish"] })} aria-label="发布方式">
                    <option value="">只读</option>
                    <option value="gitlab">GitLab 直推</option>
                    <option value="gitlab-mr">GitLab 始终 MR</option>
                  </Select>
                </Field>
                <div className="settings-actions">
                  <Button variant="primary" disabled={saving || !canSave} onClick={() => void save()}>
                    {saving ? "..." : "保存"}
                  </Button>
                  <Button variant="secondary" disabled={saving} onClick={() => { setEditing(false); setForm(EMPTY_FORM); setEditingId(""); }}>
                    取消
                  </Button>
                </div>
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
