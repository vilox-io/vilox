import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { call, StudioError } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { CatalogSourceInfo } from "../../generated/protocol";
import { Badge, Button, EmptyState, Field, Input, Select, toast } from "../../ui";

function messageOf(reason: unknown) {
  if (reason instanceof StudioError && !reason.message.includes(reason.code)) {
    return `${reason.code} · ${reason.message}`;
  }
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

const COMMUNITY_REPOSITORY = "https://github.com/vilox-io/vilox-community.git";
const COMMUNITY_CASES = "vilox-community-cases";
const COMMUNITY_SOURCES = [
  { sourceId: "vilox-community-plugins", kind: "plugin", directory: "plugins", name: "Vilox Community Plugins" },
  { sourceId: COMMUNITY_CASES, kind: "case", directory: "cases", name: "Vilox Community Cases" },
  { sourceId: "vilox-community-assets", kind: "resource", directory: "assets", name: "Vilox Community Assets" },
] as const;

interface CommunityResult {
  summary: string;
  problem?: string;
}

async function readCatalog(workspace: string) {
  const [sources, binding] = await Promise.all([
    call("catalog.sources", "", {}),
    workspace ? call("catalog.caseSource.get", workspace, {}) : { sourceId: "" },
  ]);
  return { sources, binding: binding.sourceId };
}

function communitySources(sources: CatalogSourceInfo[]) {
  const configured = new Map<string, CatalogSourceInfo>();
  const conflicts: string[] = [];
  for (const expected of COMMUNITY_SOURCES) {
    const source = sources.find(item => item.sourceId === expected.sourceId);
    if (!source) continue;
    const publish = source.publish || source.publishes?.join("、");
    if (source.kind !== expected.kind || source.repository !== COMMUNITY_REPOSITORY ||
        source.ref !== "main" || (source.directory && source.directory !== expected.directory) ||
        publish) {
      conflicts.push([
        `${source.sourceId} 已指向 ${source.repository}#${source.ref}`,
        source.kind, source.directory || "默认目录", publish ? `可发布 ${publish}` : "只读",
      ].join(" · "));
    } else {
      configured.set(source.sourceId, source);
    }
  }
  if (conflicts.length) throw new Error(`目录源 ID 冲突，已停止接入。${conflicts.join("。")}`);
  return configured;
}

function sourceProblems(source: CatalogSourceInfo) {
  return [
    source.error,
    ...(source.problems ?? []).map(item => `${item.path} · ${item.problem}`),
  ].filter(Boolean).join("。");
}

async function connectCommunity(workspace: string, signal: AbortSignal): Promise<CommunityResult | undefined> {
  const completed: string[] = [];
  let step = "检查目录源和工作区绑定";
  try {
    const initial = await readCatalog(workspace);
    let configured = communitySources(initial.sources);
    const unhealthy = [...configured.values()].find(source => source.error || source.problems?.length);
    if (workspace && unhealthy) {
      if (signal.aborted) return;
      step = `检查 ${unhealthy.sourceId}`;
      await call("catalog.check", workspace, { sourceId: unhealthy.sourceId });
      configured = communitySources(await call("catalog.sources", "", {}));
    }

    for (const expected of COMMUNITY_SOURCES) {
      if (signal.aborted) return;
      step = expected.sourceId;
      const label = `${KIND_LABEL[expected.kind]}源`;
      if (configured.has(expected.sourceId)) {
        completed.push(`${label}已复用`);
        continue;
      }
      const added = await call("catalog.source.add", "", {
        ...expected, repository: COMMUNITY_REPOSITORY, ref: "main",
      });
      completed.push(`${label}已添加`);
      const problem = sourceProblems(added);
      if (problem) throw new Error(problem);
      if (signal.aborted) return;
      configured = communitySources(await call("catalog.sources", "", {}));
    }

    for (const expected of COMMUNITY_SOURCES) {
      step = expected.sourceId;
      const source = configured.get(expected.sourceId);
      if (!source) throw new Error("目录源已发生变化，请检查当前配置。");
      const problem = sourceProblems(source);
      if (problem) throw new Error(problem);
    }

    step = "工作区用例源";
    if (!workspace) {
      completed.push("当前未选择工作区");
    } else {
      if (signal.aborted) return;
      const current = await call("catalog.caseSource.get", workspace, {});
      if (signal.aborted) return;
      if (current.sourceId) {
        completed.push(`沿用已绑定的 ${current.sourceId}`);
      } else if (initial.binding) {
        completed.push("原用例源绑定已解除，保留当前选择");
      } else {
        const bound = await call("catalog.caseSource.set", workspace, { sourceId: COMMUNITY_CASES });
        if (bound.sourceId !== COMMUNITY_CASES) throw new Error(`实际绑定为 ${bound.sourceId || "未绑定"}`);
        completed.push("当前工作区已绑定社区用例源");
      }
    }
    return { summary: completed.join(" · ") };
  } catch (reason) {
    return {
      summary: ["社区接入未完成", ...completed].join(" · "),
      problem: `${step} · ${messageOf(reason)}`,
    };
  }
}

/* 目录源:插件、用例、资源市场背后的 Git 仓库。开源默认没有任何源——市场页
   空不是故障,在这里把团队的 Git 仓配进来即可。用例中心还需要把当前工作区
   绑定到一个 kind=case 的源,才能浏览、安装和发布用例。 */
export function CatalogSources() {
  const { online, workspace, setError } = useStudio();
  const [sources, setSources] = useState<CatalogSourceInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [operation, setOperation] = useState<"manual" | "community">();
  const [communityResult, setCommunityResult] = useState<CommunityResult>();
  const pending = useRef<AbortController | null>(null);
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState<SourceForm>(EMPTY_FORM);
  const [editingId, setEditingId] = useState("");
  const [caseBinding, setCaseBinding] = useState<string>();

  const saving = operation !== undefined;
  const busy = loading || saving;
  const caseSources = sources.filter(source =>
    source.kind === "case" && (!source.error || source.sourceId === caseBinding)
  );

  useLayoutEffect(() => {
    setCaseBinding(undefined);
    setCommunityResult(undefined);
    setLoading(true);
    return () => pending.current?.abort();
  }, [online, workspace]);

  useEffect(() => {
    if (!online || !loading || saving) return;
    let active = true;
    void readCatalog(workspace)
      .then(value => {
        if (!active) return;
        setSources(value.sources);
        setCaseBinding(value.binding);
      })
      .catch(reason => { if (active) setError(messageOf(reason)); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [online, workspace, loading, saving, setError]);

  async function changeCatalog(
    kind: "manual" | "community",
    change: (signal: AbortSignal) => Promise<void>,
  ) {
    if (!online || loading || pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setOperation(kind);
    setCommunityResult(undefined);
    setError("");
    try {
      if (!navigator.locks) {
        await change(controller.signal);
        return;
      }
      await navigator.locks.request("vilox:catalog-sources", { ifAvailable: true }, async lock => {
        if (!lock) throw new Error("另一个 Studio 页面正在更改目录源。");
        if (!controller.signal.aborted) await change(controller.signal);
      });
    } catch (reason) {
      if (!controller.signal.aborted) setError(messageOf(reason));
    } finally {
      pending.current = null;
      setOperation(undefined);
      setLoading(true);
    }
  }

  function joinCommunity() {
    return changeCatalog("community", async signal => {
      const result = await connectCommunity(workspace, signal);
      if (!signal.aborted) setCommunityResult(result);
    });
  }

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

  function save() {
    return changeCatalog("manual", async signal => {
      await call("catalog.source.add", "", {
        sourceId: form.sourceId.trim(),
        kind: form.kind,
        repository: form.repository.trim(),
        ref: form.ref.trim(),
        name: form.name.trim(),
        directory: form.directory.trim(),
        ...(form.publish ? { publish: form.publish } : {}),
      });
      if (signal.aborted) return;
      toast(editingId ? "目录源已更新" : "目录源已添加", "ok");
      setEditing(false);
      setForm(EMPTY_FORM);
      setEditingId("");
    });
  }

  function remove(source: CatalogSourceInfo) {
    return changeCatalog("manual", async signal => {
      await call("catalog.source.remove", "", { sourceId: source.sourceId });
      if (!signal.aborted) toast("目录源已删除", "ok");
    });
  }

  function bindCaseSource(sourceId: string) {
    if (!workspace) return;
    return changeCatalog("manual", async signal => {
      const binding = await call("catalog.caseSource.set", workspace, { sourceId });
      if (signal.aborted) return;
      setCaseBinding(binding.sourceId);
      toast(binding.sourceId ? "用例中心已绑定" : "用例中心已解绑", "ok");
    });
  }

  const canSave = Boolean(
    form.sourceId.trim() && form.repository.trim() && form.ref.trim(),
  );

  return (
    <section className="settings-section" aria-label="目录源">
      <div className="settings-section-head">
        <div>
          <h3>目录源</h3>
          <p className="settings-note">从 Git 仓库浏览插件、用例和资源。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => { setError(""); setLoading(true); }}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={startAdd}>
            添加源
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后配置目录源。</p>
      ) : (
        <div className="settings-stack">
          {!navigator.locks && (
            <p className="settings-note">此浏览器仅能防止本页重复提交，请在同一个页面更改目录源。</p>
          )}
          <div className="settings-card">
            <div className="settings-row">
              <div className="settings-row-copy">
                <span className="settings-row-title">vilox-io/vilox-community · main</span>
                <span className="settings-row-note">
                  点击接入三个只读目录源。当前工作区尚未绑定用例源时，将绑定社区用例源。插件需在市场单独安装。
                </span>
              </div>
              <Button
                variant="primary"
                size="sm"
                disabled={busy || editing}
                disabledReason={editing ? "请先保存或取消目录源编辑" : undefined}
                onClick={() => void joinCommunity()}
              >
                {operation === "community" ? "正在接入…" : "接入 Vilox 社区"}
              </Button>
            </div>
            {communityResult && (
              <div className="settings-row" role={communityResult.problem ? "alert" : "status"}>
                <div className="settings-row-copy">
                  <span className="settings-row-title">{communityResult.summary}</span>
                  {communityResult.problem && (
                    <span className="settings-row-note catalog-source-error">{communityResult.problem}</span>
                  )}
                </div>
              </div>
            )}
          </div>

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
                    value={caseBinding ?? ""}
                    disabled={busy || caseBinding === undefined || !caseSources.length}
                    onChange={event => void bindCaseSource(event.target.value)}
                    aria-label="用例源绑定"
                  >
                    <option value="">{caseBinding === undefined ? (busy ? "正在读取绑定…" : "绑定读取失败") : "未绑定"}</option>
                    {caseSources.map(source => (
                      <option key={source.sourceId} value={source.sourceId} disabled={Boolean(source.error)}>
                        {source.name} · {source.repository}
                      </option>
                    ))}
                  </Select>
                </div>
                {!busy && !caseSources.length && (
                  <div className="settings-row settings-row--note">
                    <span className="settings-row-note">请先接入社区或添加可用的用例目录源。</span>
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
                      <Button variant="ghost" size="sm" icon={<Pencil size={15} strokeWidth={1.75} />} disabled={busy} onClick={() => startEdit(source)}>
                        编辑
                      </Button>
                      <Button variant="ghost" size="sm" icon={<Trash2 size={15} strokeWidth={1.75} />} disabled={busy} onClick={() => void remove(source)}>
                        删除
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            ) : (
              !busy && <EmptyState
                title="还没有目录源"
                description="接入 Vilox 社区，或添加团队的 Git 仓库。"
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
                  <Button variant="primary" disabled={busy || !canSave} onClick={() => void save()}>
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
