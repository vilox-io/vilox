import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { call, callWithCursor, StudioError } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { CatalogSourceInfo, CatalogSourcePreview } from "../../generated/protocol";
import { Badge, Button, Dialog, EmptyState, Field, Input, Select, toast } from "../../ui";

function messageOf(reason: unknown) {
  if (reason instanceof StudioError && !reason.message.includes(reason.code)) {
    return `${reason.code} · ${reason.message}`;
  }
  return reason instanceof Error ? reason.message : String(reason);
}

const KIND_LABEL: Record<CatalogSourceInfo["kind"], string> = {
  repository: "仓库",
  plugin: "插件",
  case: "用例",
  resource: "资源",
};

const PUBLISH_LABEL: Record<NonNullable<CatalogSourceInfo["publish"]>, string> = {
  gitlab: "GitLab 直推",
  "gitlab-mr": "GitLab MR",
};

interface SourceForm {
  kind: CatalogSourceInfo["kind"];
  repository: string;
  ref: string;
  name: string;
  directory: string;
  publish: "" | NonNullable<CatalogSourceInfo["publish"]>;
}

const EMPTY_FORM: SourceForm = {
  kind: "repository",
  repository: "",
  ref: "main",
  name: "",
  directory: ".",
  publish: "",
};

const COMMUNITY_REPOSITORY = "https://github.com/vilox-io/vilox-community.git";
const COMMUNITY_SOURCE_ID = "vilox-community";
const COMMUNITY_NAME = "Vilox Community";

interface CommunityResult {
  summary: string;
  problem?: string;
}

interface SourcePreviewState {
  result?: CatalogSourcePreview;
  error?: string;
}

function SourcePreview({ value }: { value: SourcePreviewState }) {
  const { result, error } = value;
  return (
    <div className="settings-card" role={error ? "alert" : "status"}>
      <div className="settings-row">
        <div className="settings-row-copy">
          {error ? (
            <span className="settings-row-note catalog-source-error">{error}</span>
          ) : result ? (
            <>
              <span className="settings-row-title">
                {result.source.name || result.source.sourceId}
                <Badge tone={result.replaces ? "warn" : "muted"}>
                  {result.replaces ? `将替换「${result.source.sourceId}」的现有配置` : "将作为新源添加"}
                </Badge>
              </span>
              <span className="settings-row-note">
                插件 {result.plugins} · 用例 {result.cases} · 资源 {result.resources}
                {result.source.revision ? ` · ${result.source.revision}` : ""}
              </span>
              {result.source.error && (
                <span className="settings-row-note catalog-source-error">{result.source.error}</span>
              )}
              {result.source.problems?.map(problem => (
                <span className="settings-row-note catalog-source-error" key={problem.path + problem.problem}>
                  <code>{problem.path}</code> · {problem.problem}
                </span>
              ))}
            </>
          ) : null}
        </div>
      </div>
    </div>
  );
}

async function readCatalog(workspace: string) {
  const [sources, binding] = await Promise.all([
    call("catalog.sources", workspace, {}),
    workspace ? call("catalog.caseSource.get", workspace, {}) : { sourceId: "" },
  ]);
  return { sources, binding: binding.sourceId };
}

function sourceProblems(source: CatalogSourceInfo) {
  const count = source.problems?.length ?? 0;
  return count ? `${count} 个条目无法读取，其余条目可用。请在来源列表查看路径和原因。` : "";
}

function communitySource(sources: CatalogSourceInfo[]) {
  const source = sources.find(item => item.sourceId === COMMUNITY_SOURCE_ID);
  if (!source) return undefined;
  const publish = source.publish || source.publishes?.join("、");
  const matches = source.kind === "repository" &&
    source.repository === COMMUNITY_REPOSITORY &&
    source.ref === "main" &&
    (!source.directory || source.directory === ".") &&
    !publish;
  if (!matches) {
    throw new Error([
      `扩展源 ID 冲突，已停止接入。${source.sourceId}`,
      `已指向 ${source.repository}#${source.ref}`,
      KIND_LABEL[source.kind],
      source.directory || ".",
      publish ? `可发布 ${publish}` : "只读",
    ].join(" · "));
  }
  return source;
}

async function connectCommunity(workspace: string, signal: AbortSignal): Promise<CommunityResult | undefined> {
  const completed: string[] = [];
  let step = "检查扩展源";
  try {
    const initial = await call("catalog.sources", workspace, {});
    let current = communitySource(initial);
    if (current) {
      if (signal.aborted) return;
      step = `刷新 ${COMMUNITY_SOURCE_ID}`;
      await call("catalog.check", workspace, { sourceId: COMMUNITY_SOURCE_ID });
      if (signal.aborted) return;
      current = communitySource(await call("catalog.sources", workspace, {}));
    }

    if (signal.aborted) return;
    step = COMMUNITY_SOURCE_ID;
    if (current) {
      completed.push("社区扩展源已复用并刷新");
    } else {
      const added = await call("catalog.source.add", workspace, {
        sourceId: COMMUNITY_SOURCE_ID,
        repository: COMMUNITY_REPOSITORY,
        name: COMMUNITY_NAME,
      });
      completed.push("社区扩展源已添加");
      if (added.error) throw new Error(added.error);
      if (signal.aborted) return;
      current = communitySource(await call("catalog.sources", workspace, {}));
    }

    if (!current) throw new Error("扩展源已发生变化，请检查当前配置。");
    if (current.error) throw new Error(current.error);
    const details = sourceProblems(current);
    if (details) completed.push(details);
    return { summary: completed.join(" · ") };
  } catch (reason) {
    return {
      summary: ["社区接入未完成", ...completed].join(" · "),
      problem: `${step} · ${messageOf(reason)}`,
    };
  }
}

export function CatalogSources() {
  const { online, workspace, setError, navigate } = useStudio();
  const [sources, setSources] = useState<CatalogSourceInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [operation, setOperation] = useState<"manual" | "community">();
  const [communityResult, setCommunityResult] = useState<CommunityResult>();
  const pending = useRef<AbortController | null>(null);
  const [editing, setEditing] = useState(false);
  const [form, setForm] = useState<SourceForm>(EMPTY_FORM);
  const [editingId, setEditingId] = useState("");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [caseBinding, setCaseBinding] = useState<string>();
  const [removeTarget, setRemoveTarget] = useState<CatalogSourceInfo>();
  const [addedSource, setAddedSource] = useState("");
  const [preview, setPreview] = useState<SourcePreviewState>();
  const [previewing, setPreviewing] = useState(false);
  const previewRequest = useRef<AbortController | null>(null);
  const [publishStatus, setPublishStatus] = useState("");

  const editor = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!editing) return;
    editor.current?.scrollIntoView({ block: "nearest" });
    editor.current?.querySelector("input")?.focus({ preventScroll: true });
  }, [editing, editingId]);

  const saving = operation !== undefined;
  const busy = loading || saving;
  const caseSources = sources.filter(source =>
    (source.publishes?.includes("case") || source.sourceId === caseBinding)
  );

  useLayoutEffect(() => {
    setCaseBinding(undefined);
    setCommunityResult(undefined);
    setRemoveTarget(undefined);
    setAddedSource("");
    discardPreview();
    setLoading(true);
    return () => {
      pending.current?.abort();
      previewRequest.current?.abort();
    };
  }, [online, workspace]);

  const showPublishStatus = online && editing && advancedOpen && Boolean(form.publish);
  useEffect(() => {
    setPublishStatus("");
    if (!workspace || !showPublishStatus) return;
    const controller = new AbortController();
    void callWithCursor(["env.vars.get", workspace, {}], controller.signal).then(({ result }) => {
      if (controller.signal.aborted) return;
      const token = result.values.GITLAB_TOKEN;
      setPublishStatus(!token?.set ? "GITLAB_TOKEN 未配置" : token.publishOrigin
        ? `GITLAB_TOKEN 已配置，允许发布到 ${token.publishOrigin}`
        : "GITLAB_TOKEN 已配置，尚未指定发布主机");
    }).catch(() => {
      if (!controller.signal.aborted) setPublishStatus("GITLAB_TOKEN 状态读取失败");
    });
    return () => controller.abort();
  }, [workspace, showPublishStatus]);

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
    setAddedSource("");
    setError("");
    try {
      if (!navigator.locks) {
        await change(controller.signal);
        return;
      }
      await navigator.locks.request("vilox:catalog-sources", { ifAvailable: true }, async lock => {
        if (!lock) throw new Error("另一个 Studio 页面正在更改扩展源。");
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

  function refreshSources() {
    return changeCatalog("manual", async () => {
      await call("catalog.check", workspace, {});
    });
  }

  function update(patch: Partial<SourceForm>) {
    discardPreview();
    setForm(current => ({ ...current, ...patch }));
  }

  function discardPreview() {
    previewRequest.current?.abort();
    previewRequest.current = null;
    setPreview(undefined);
    setPreviewing(false);
  }

  function startAdd() {
    setForm(EMPTY_FORM);
    setEditingId("");
    setAdvancedOpen(false);
    setAddedSource("");
    discardPreview();
    setEditing(true);
  }

  function startEdit(source: CatalogSourceInfo) {
    setForm({
      kind: source.kind,
      repository: source.repository,
      ref: source.ref || "main",
      name: source.name,
      directory: source.directory || (source.kind === "repository" ? "." : ""),
      publish: source.publish ?? "",
    });
    setEditingId(source.sourceId);
    setAdvancedOpen(true);
    setAddedSource("");
    discardPreview();
    setEditing(true);
  }

  function cancelEdit() {
    setEditing(false);
    setForm(EMPTY_FORM);
    setEditingId("");
    setAdvancedOpen(false);
    discardPreview();
  }

  function sourceParams() {
    return {
      ...(editingId ? { sourceId: editingId, kind: form.kind } : {}),
      repository: form.repository.trim(),
      ...(form.ref.trim() ? { ref: form.ref.trim() } : {}),
      ...(form.name.trim() ? { name: form.name.trim() } : {}),
      ...(form.directory.trim() ? { directory: form.directory.trim() } : {}),
      ...(form.publish ? { publish: form.publish } : {}),
    };
  }

  function previewSource() {
    if (!online || loading || pending.current || previewing || !canSave) return;
    const controller = new AbortController();
    previewRequest.current = controller;
    setPreviewing(true);
    setPreview(undefined);
    void callWithCursor(["catalog.source.preview", workspace, sourceParams()], controller.signal)
      .then(({ result }) => {
        if (!controller.signal.aborted) setPreview({ result });
      })
      .catch(reason => {
        if (!controller.signal.aborted) setPreview({ error: messageOf(reason) });
      })
      .finally(() => {
        if (controller.signal.aborted) return;
        previewRequest.current = null;
        setPreviewing(false);
      });
  }

  function save() {
    return changeCatalog("manual", async signal => {
      const wasEditing = Boolean(editingId);
      const saved = await call("catalog.source.add", workspace, sourceParams());
      if (signal.aborted) return;
      if (saved.error) {
        toast("扩展源已保存，同步失败。请在来源列表查看原因。", "err");
      } else if (saved.problems?.length) {
        toast(`扩展源已保存。${sourceProblems(saved)}`, "info");
      } else {
        toast(editingId ? "扩展源已更新" : "扩展源已添加", "ok");
      }
      cancelEdit();
      if (!wasEditing) setAddedSource(saved.name || saved.sourceId);
    });
  }

  function removeSource(source: CatalogSourceInfo) {
    return changeCatalog("manual", async signal => {
      await call("catalog.source.remove", workspace, { sourceId: source.sourceId });
      if (!signal.aborted) toast("扩展源已删除", "ok");
    });
  }

  async function confirmRemove() {
    if (!removeTarget || !online || busy || pending.current) return;
    await removeSource(removeTarget);
    setRemoveTarget(undefined);
  }

  function bindCaseSource(sourceId: string) {
    if (!workspace) return;
    return changeCatalog("manual", async signal => {
      const binding = await call("catalog.caseSource.set", workspace, { sourceId });
      if (signal.aborted) return;
      setCaseBinding(binding.sourceId);
      toast(binding.sourceId ? "已设置默认发布目标" : "已清除默认发布目标", "ok");
    });
  }

  const canSave = Boolean(form.repository.trim());

  return (
    <section className="settings-section" aria-label="扩展源">
      <div className="settings-section-head">
        <div>
          <h3>扩展源</h3>
          <p className="settings-note">一次接入 Git 仓库，即可发现其中的插件、用例和资源。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => void refreshSources()}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Plus size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={startAdd}>
            添加仓库
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后配置扩展源。</p>
      ) : (
        <div className="settings-stack">
          {!navigator.locks && (
            <p className="settings-note">此浏览器仅能防止本页重复提交，请在同一个页面更改扩展源。</p>
          )}
          <div className="settings-card">
            <div className="settings-row">
              <div className="settings-row-copy">
                <span className="settings-row-title">vilox-io/vilox-community · main</span>
                <span className="settings-row-note">
                  接入后可浏览社区插件、用例和资源，按需安装。
                </span>
              </div>
              <Button
                variant="primary"
                size="sm"
                disabled={busy || editing}
                disabledReason={editing ? "请先保存或取消扩展源编辑" : undefined}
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

          {workspace && caseSources.length > 0 && (
            <div className="settings-group">
              <span className="settings-group-label">用例发布</span>
              <div className="settings-card">
                <div className="settings-row">
                  <span className="settings-row-title">默认发布目标</span>
                  <Select
                    value={caseBinding ?? ""}
                    disabled={busy || caseBinding === undefined}
                    onChange={event => void bindCaseSource(event.target.value)}
                    aria-label="默认发布目标"
                  >
                    <option value="">{caseBinding === undefined ? (busy ? "正在读取…" : "读取失败") : "发布时选择"}</option>
                    {caseSources.map(source => (
                      <option key={source.sourceId} value={source.sourceId} disabled={Boolean(source.error) || !source.publishes?.includes("case")}>
                        {source.name} · {source.repository}{!source.publishes?.includes("case") ? "（只读）" : ""}
                      </option>
                    ))}
                  </Select>
                </div>
              </div>
            </div>
          )}

          {addedSource && (
            <div className="settings-card" role="status">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">已添加扩展源「{addedSource}」</span>
                  <span className="settings-row-note">可以前往扩展页的其他分类查看新内容。</span>
                </div>
                <div className="settings-actions">
                  <Button variant="secondary" size="sm" onClick={() => navigate("extensions", { extensionTab: "plugins" })}>
                    插件
                  </Button>
                  <Button variant="secondary" size="sm" onClick={() => navigate("extensions", { extensionTab: "cases" })}>
                    用例包
                  </Button>
                  <Button variant="secondary" size="sm" onClick={() => navigate("extensions", { extensionTab: "resources" })}>
                    资源
                  </Button>
                </div>
              </div>
            </div>
          )}

          <div className="settings-group">
            <span className="settings-group-label">已配置的源</span>
            {sources.length ? (
              <div className="settings-card catalog-source-list">
                {sources.map(source => {
                  const customDirectory = source.directory && source.directory !== "." ? ` · ${source.directory}` : "";
                  return (
                    <div className="settings-row catalog-source-row" key={source.sourceId}>
                      <div className="settings-row-copy">
                        <span className="settings-row-title">
                          {source.name}
                          <Badge tone="muted">{KIND_LABEL[source.kind]}</Badge>
                          {source.publish ? (
                            <Badge tone="info">{PUBLISH_LABEL[source.publish]}</Badge>
                          ) : (
                            <Badge tone="muted">只读</Badge>
                          )}
                          {source.error ? (
                            <Badge tone="err">不可达</Badge>
                          ) : source.problems?.length ? (
                            <Badge tone="warn">{source.problems.length} 个条目异常</Badge>
                          ) : (
                            <Badge tone="ok">已同步</Badge>
                          )}
                        </span>
                        <code className="settings-row-path" title={`${source.repository}#${source.ref}${customDirectory}`}>
                          {source.repository}#{source.ref}{customDirectory}
                        </code>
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
                        <Button variant="ghost" size="sm" icon={<Trash2 size={15} strokeWidth={1.75} />} disabled={busy} onClick={() => setRemoveTarget(source)}>
                          删除
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>
            ) : (
              !busy && <EmptyState
                title="还没有扩展源"
                description="接入 Vilox 社区，或添加团队的 Git 仓库。"
              />
            )}
          </div>

          {editing && (
            <div className="settings-group">
              <span className="settings-group-label">{editingId ? "编辑扩展源" : "添加扩展源"}</span>
              <div ref={editor} className="settings-form envvar-editor catalog-source-form">
                <Field label="仓库" hint="Git 仓库 URL（https/ssh）或本机路径。默认从仓库根目录发现 plugins/、cases/、assets/。">
                  <Input value={form.repository} disabled={saving} placeholder="https://github.com/team/extensions.git" autoComplete="off" onChange={event => update({ repository: event.target.value })} />
                </Field>
                <Field label="显示名" hint="可选，用于在列表中区分来源。">
                  <Input value={form.name} disabled={saving} placeholder="团队扩展库" autoComplete="off" onChange={event => update({ name: event.target.value })} />
                </Field>
                <button
                  type="button"
                  className="catalog-source-advanced-toggle"
                  aria-expanded={advancedOpen}
                  onClick={() => setAdvancedOpen(open => !open)}
                >
                  <ChevronDown size={14} strokeWidth={1.75} className={advancedOpen ? "is-open" : ""} aria-hidden="true" />
                  {advancedOpen ? "收起高级选项" : "高级选项"}
                </button>
                {advancedOpen && (
                  <>
                    <Field label="分支 / Ref" hint="跟踪的分支或 ref，默认 main。">
                      <Input value={form.ref} disabled={saving} placeholder="main" autoComplete="off" onChange={event => update({ ref: event.target.value })} />
                    </Field>
                    <Field label="目录" hint="默认 .，即仓库根目录；也可指定仓库内的自定义根目录。">
                      <Input value={form.directory} disabled={saving} placeholder="." autoComplete="off" onChange={event => update({ directory: event.target.value })} />
                    </Field>
                    <Field label="发布权限" hint={publishStatus || "GitLab 发布需要 HTTPS 仓库地址。请在环境变量中为 GITLAB_TOKEN 指定允许发布的主机和端口。"}>
                      <Select value={form.publish} disabled={saving} onChange={event => update({ publish: event.target.value as SourceForm["publish"] })} aria-label="发布权限">
                        <option value="">只读</option>
                        <option value="gitlab">GitLab 直推</option>
                        <option value="gitlab-mr">GitLab 始终 MR</option>
                      </Select>
                    </Field>
                  </>
                )}
                <div className="settings-actions">
                  <Button variant="primary" disabled={busy || !canSave} onClick={() => void save()}>
                    {saving ? "..." : editingId ? "保存" : "添加"}
                  </Button>
                  <Button variant="secondary" disabled={busy || previewing || !canSave} onClick={previewSource}>
                    {previewing ? "正在预览…" : "预览来源"}
                  </Button>
                  <Button variant="secondary" disabled={saving} onClick={cancelEdit}>
                    取消
                  </Button>
                </div>
                {preview && <SourcePreview value={preview} />}
              </div>
            </div>
          )}
        </div>
      )}
      <Dialog
        open={Boolean(removeTarget)}
        onClose={() => { if (!busy) setRemoveTarget(undefined); }}
        title="删除扩展源"
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={() => setRemoveTarget(undefined)}>
              取消
            </Button>
            <Button variant="danger" disabled={busy} onClick={() => void confirmRemove()}>
              {busy ? "正在删除…" : "删除"}
            </Button>
          </>
        }
      >
        <p>确定删除扩展源「{removeTarget?.name ?? ""}」？</p>
        <p>移除后，当前工作区将停止同步并解除关联的发布目标。已安装内容和本地文件会保留。</p>
      </Dialog>
    </section>
  );
}
