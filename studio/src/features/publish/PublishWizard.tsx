import { useEffect, useState } from "react";
import { ArrowLeft, ArrowRight, Check, FileCode2, GitBranch, Package, Upload } from "lucide-react";
import type { CatalogEntryRef, CatalogPlan, CatalogSource, CatalogSourceInfo, PublishPreview } from "../../generated/protocol";
import { Badge, Button, Dialog, Field, Skeleton, toast } from "../../ui";
import {
  appendPublishRecord,
  applyMarketPlan,
  entryKey,
  getBoundCaseSourceId,
  listCatalogSources,
  listMarketEntries,
  listWorkspaceCasePackages,
  planPublish,
  publishSourcesForKind,
  publishTargetSource,
  type MarketEntryDetail,
  type MarketKind,
  type WorkspaceCasePackage,
} from "../cases/market-data";

type PublishType = "resource" | "case" | "plugin";

const typeOptions: Array<{
  id: PublishType;
  title: string;
  description: string;
  icon: typeof Package;
}> = [
  {
    id: "case",
    title: "用例",
    description: "把应用里的 .vilox.ts 用例包发布到团队用例仓。",
    icon: Upload,
  },
  {
    id: "resource",
    title: "资源",
    description: "新增或更新协议、代码、Mock 资源的引用描述符。",
    icon: FileCode2,
  },
  {
    id: "plugin",
    title: "插件",
    description: "把带 vendor/ 的 Vilox Go 插件源码发布到团队插件仓。",
    icon: Package,
  },
];

const typeLabel: Record<PublishType, string> = {
  resource: "资源",
  case: "用例",
  plugin: "插件",
};

function conflictCount(plan?: CatalogPlan) {
  return plan?.items.reduce((total, item) => total + item.conflicts.length, 0) ?? 0;
}

function missingPermissions(plan?: CatalogPlan) {
  return plan?.items.flatMap(item => item.missingPermissions) ?? [];
}


function PublishPreviewPanel({ preview }: { preview: PublishPreview }) {
  return (
    <div className="market-publish-preview">
      <section className="market-publish-preview-section">
        <h3>目标源</h3>
        <dl className="market-definition-list">
          <div><dt>来源</dt><dd>{preview.targetSource.sourceId}</dd></div>
          <div><dt>仓库</dt><dd><code>{preview.targetSource.repository}</code></dd></div>
          <div><dt>分支</dt><dd>{preview.targetSource.branch}</dd></div>
          <div><dt>清单</dt><dd><code>{preview.targetSource.manifestPath}</code></dd></div>
        </dl>
      </section>
      <section className="market-publish-preview-section">
        <h3>文件清单</h3>
        <ul className="market-file-list">
          {preview.files.map(file => (
            <li key={file.path}>
              <Badge tone={file.change === "add" ? "ok" : file.change === "delete" ? "err" : "warn"}>
                {file.change === "add" ? "新增" : file.change === "delete" ? "删除" : "修改"}
              </Badge>
              <code>{file.path}</code>
            </li>
          ))}
        </ul>
      </section>
      <section className="market-publish-preview-section">
        <h3>分支规则</h3>
        <ol className="market-branch-rules">
          {preview.branchRules.map(rule => <li key={rule}>{rule}</li>)}
        </ol>
      </section>
    </div>
  );
}

export function PublishWizard({
  open,
  workspace,
  online,
  onClose,
  onPublished,
}: {
  open: boolean;
  workspace: string;
  online: boolean;
  onClose: () => void;
  onPublished: () => void;
}) {
  const [step, setStep] = useState(1);
  const [kind, setKind] = useState<PublishType>("case");
  const [selection, setSelection] = useState("");
  const [sourceId, setSourceId] = useState("");
  const [entries, setEntries] = useState<MarketEntryDetail[]>([]);
  const [workspaceCases, setWorkspaceCases] = useState<WorkspaceCasePackage[]>([]);
  const [sources, setSources] = useState<CatalogSourceInfo[]>([]);
  const [entriesLoading, setEntriesLoading] = useState(false);
  const [entriesError, setEntriesError] = useState("");
  const [plan, setPlan] = useState<CatalogPlan>();
  const [preview, setPreview] = useState<PublishPreview>();
  const [boundCaseSourceId, setBoundCaseSourceId] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const catalogEntry = entries.find(item => entryKey(item.entry) === selection)?.entry;
  const workspaceCase = workspaceCases.find(item => item.packageId === selection);
  const selectedEntry: CatalogEntryRef | undefined = kind === "case"
    ? workspaceCase && {
        sourceId: "",
        kind: "case",
        entryId: workspaceCase.packageId,
        revision: "",
        displayName: workspaceCase.title,
      }
    : catalogEntry;
  const publishSources = publishSourcesForKind(sources, kind as MarketKind);
  const selectedInfo = publishSources.find(source => source.sourceId === sourceId)
    ?? publishSources.find(source => source.sourceId === catalogEntry?.sourceId)
    ?? publishSources.find(source => kind === "case" && source.sourceId === boundCaseSourceId)
    ?? (publishSources.length === 1 ? publishSources[0] : undefined);
  const selectedSource: CatalogSource | undefined =
    selectedInfo && selectedEntry
      ? publishTargetSource(selectedInfo, selectedEntry.kind, selectedEntry.entryId)
      : undefined;
  const missingPluginVendor = Boolean(
    kind === "plugin"
    && preview
    && !preview.files.some(file => file.path === preview.targetSource.manifestPath.replace(/plugin\.json$/, "vendor/modules.txt")),
  );
  const blockers = conflictCount(plan) + missingPermissions(plan).length;
  const apiAvailable = online;
  const canPreview = Boolean(selectedEntry && selectedSource && workspace && apiAvailable);

  useEffect(() => {
    if (!open) return;
    setEntriesLoading(true);
    setEntriesError("");
    setEntries([]);
    setWorkspaceCases([]);
    setSelection("");
    setSourceId("");
    setBoundCaseSourceId("");
    setPlan(undefined);
    setPreview(undefined);
    const loadEntries = kind === "case"
      ? listWorkspaceCasePackages(workspace).then(setWorkspaceCases)
      : listMarketEntries(kind as MarketKind, "", workspace).then(setEntries);
    const loadCaseSource = kind === "case" && workspace
      ? getBoundCaseSourceId(workspace).then(setBoundCaseSourceId)
      : Promise.resolve();
    void Promise.all([
      loadEntries,
      listCatalogSources(workspace).then(setSources),
      loadCaseSource,
    ])
      .catch(cause => setEntriesError(cause instanceof Error ? cause.message : "读取发布内容失败"))
      .finally(() => setEntriesLoading(false));
  }, [kind, open, workspace]);

  function reset() {
    setStep(1);
    setKind("case");
    setSelection("");
    setSourceId("");
    setPlan(undefined);
    setPreview(undefined);
    setBusy(false);
    setError("");
  }

  function chooseKind(next: PublishType) {
    setKind(next);
    setSelection("");
    setSourceId("");
    setPlan(undefined);
    setPreview(undefined);
    setError("");
  }

  function close() {
    reset();
    onClose();
  }

  function next() {
    if (step === 1) {
      if (!selectedEntry) {
        setError("先选择要发布的内容。");
        return;
      }
      setError("");
      setStep(2);
    }
  }

  async function loadPreview() {
    if (!selectedEntry) {
      setError("先选择要发布的内容。");
      return;
    }
    if (!workspace) {
      setError("先选择目标应用。");
      return;
    }
    if (!apiAvailable) {
      setError("引擎未连接，无法读取真实市场目录。");
      return;
    }
    if (!selectedSource) {
      setError("没有可写入的发布目标源。检查 catalog 源配置与可达性。");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const nextPlan = await planPublish(workspace, selectedEntry, selectedSource);
      if (!nextPlan.publishPreview) throw new Error("Engine 未返回发布预览");
      setPreview(nextPlan.publishPreview);
      setPlan(nextPlan);
      setStep(3);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取发布预览失败");
    } finally {
      setBusy(false);
    }
  }

  async function submit() {
    if (!plan || !preview || !selectedEntry) return;
    if (missingPluginVendor) {
      setError("缺少 vendor/，请先运行 go mod vendor");
      return;
    }
    if (blockers) {
      setError("发布计划仍有冲突或缺失权限，处理后重新预览。");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const result = await applyMarketPlan(workspace, plan);
      if (!result.publishResult) throw new Error("Engine 未返回发布结果");
      const publishResult = result.publishResult;
      appendPublishRecord({
        id: `publish-${Date.now()}`,
        title: selectedEntry.displayName ?? selectedEntry.entryId,
        kind: selectedEntry.kind,
        entry: selectedEntry,
        targetSource: preview.targetSource,
        createdAt: new Date().toISOString(),
        ...publishResult,
      });
      toast("发布已提交", "ok");
      reset();
      onPublished();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "提交发布失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open={open}
      onClose={close}
      title="发布到市场"
      footer={
        <>
          <Button variant="ghost" onClick={close}>取消</Button>
          {step > 1 && (
            <Button
              variant="secondary"
              icon={<ArrowLeft size={15} strokeWidth={1.75} />}
              disabled={busy}
              onClick={() => {
                setError("");
                setStep(current => current - 1);
              }}
            >
              上一步
            </Button>
          )}
          {step === 1 && (
            <Button
              variant="primary"
              icon={<ArrowRight size={15} strokeWidth={1.75} />}
              onClick={next}
            >
              下一步
            </Button>
          )}
          {step === 2 && (
            <Button
              variant="primary"
              icon={<ArrowRight size={15} strokeWidth={1.75} />}
              disabled={busy || !canPreview}
              disabledReason={!workspace ? "未选择应用" : !apiAvailable ? "引擎未连接" : undefined}
              onClick={() => void loadPreview()}
            >
              {busy ? "生成预览…" : "生成预览"}
            </Button>
          )}
          {step === 3 && (
            <Button
              variant="primary"
              icon={<Upload size={15} strokeWidth={1.75} />}
              disabled={busy || blockers > 0 || missingPluginVendor}
              disabledReason={missingPluginVendor
                ? "缺少 vendor/，请先运行 go mod vendor"
                : blockers
                  ? "发布计划存在阻断项"
                  : undefined}
              onClick={() => void submit()}
            >
              {busy ? "提交中…" : "提交发布"}
            </Button>
          )}
        </>
      }
    >
      <div className="market-publish-wizard">
        <ol className="market-wizard-steps" aria-label="发布步骤">
          <li className={step >= 1 ? "is-current" : ""}>
            <span>{step > 1 ? <Check size={13} strokeWidth={2} /> : 1}</span>
            选择类型
          </li>
          <li className={step >= 2 ? "is-current" : ""}>
            <span>{step > 2 ? <Check size={13} strokeWidth={2} /> : 2}</span>
            内容与预览
          </li>
          <li className={step >= 3 ? "is-current" : ""}>
            <span>3</span>
            提交
          </li>
        </ol>

        {step === 1 && (
          <div className="market-publish-step">
            <section>
              <h3>发布类型</h3>
              <div className="market-publish-type-grid">
                {typeOptions.map(option => {
                  const Icon = option.icon;
                  return (
                    <button
                      type="button"
                      key={option.id}
                      className={"market-publish-type" + (kind === option.id ? " is-selected" : "")}
                      onClick={() => chooseKind(option.id)}
                    >
                      <Icon size={20} strokeWidth={1.6} />
                      <strong>{option.title}</strong>
                      <span>{option.description}</span>
                    </button>
                  );
                })}
              </div>
            </section>
            <section>
              <h3>选择{typeLabel[kind]}</h3>
              {entriesLoading && <Skeleton lines={4} />}
              {entriesError && <p className="market-error-text" role="alert">{entriesError}</p>}
              {!entriesLoading && !entriesError && kind === "case" && (
                <>
                  {!workspace && (
                    <p className="market-muted">选择应用后才能读取其中的用例。</p>
                  )}
                  {workspace && !workspaceCases.length && (
                    <p className="market-muted">当前应用没有可发布的用例包。用例需要位于 cases/&lt;名称&gt;/ 并带有 case.json 清单。</p>
                  )}
                  <div className="market-publish-entry-list">
                    {workspaceCases.map(item => (
                      <button
                        type="button"
                        key={item.packageId}
                        className={"market-publish-entry" + (selection === item.packageId ? " is-selected" : "")}
                        onClick={() => setSelection(item.packageId)}
                      >
                        <span>
                          <strong>{item.title}</strong>
                          <small>{item.files.length} 个用例文件 · {item.platforms.join(" / ") || "未声明平台"}</small>
                        </span>
                        <Badge tone="muted">{item.packageId}</Badge>
                      </button>
                    ))}
                  </div>
                </>
              )}
              {!entriesLoading && !entriesError && (kind === "resource" || kind === "plugin") && (
                <>
                  {!entries.length && (
                    <p className="market-muted">当前目录没有可发布的{typeLabel[kind]}。</p>
                  )}
                  <div className="market-publish-entry-list">
                    {entries.map(item => (
                      <button
                        type="button"
                        key={entryKey(item.entry)}
                        className={"market-publish-entry" + (selection === entryKey(item.entry) ? " is-selected" : "")}
                        onClick={() => {
                          setSelection(entryKey(item.entry));
                          setSourceId(item.entry.sourceId);
                        }}
                      >
                        <span>
                          <strong>{item.entry.displayName ?? item.entry.entryId}</strong>
                          <small>{item.description}</small>
                        </span>
                        <Badge tone="muted">{item.entry.version ?? item.entry.revision.slice(0, 8)}</Badge>
                      </button>
                    ))}
                  </div>
                </>
              )}
            </section>
          </div>
        )}

        {step === 2 && (
          <div className="market-publish-step">
            <div className="market-publish-selection">
              <span>发布内容</span>
              <strong>{selectedEntry?.displayName ?? selectedEntry?.entryId}</strong>
              <Badge tone="muted">{typeLabel[kind]}</Badge>
            </div>
            <Field label="目标源">
              <select
                className="market-select"
                value={selectedInfo?.sourceId ?? ""}
                onChange={event => setSourceId(event.target.value)}
              >
                {!selectedInfo && <option value="">选择发布目标</option>}
                {publishSources.map(source => (
                  <option key={source.sourceId} value={source.sourceId}>
                    {source.name} · {source.repository}
                  </option>
                ))}
              </select>
            </Field>
            {!publishSources.length && !entriesLoading && (
              <p className="market-error-text" role="alert">
                没有接受{typeLabel[kind]}发布的目录源。请检查目录源配置。
              </p>
            )}
            {selectedSource && (
              <div className="market-source-note">
                <GitBranch size={16} strokeWidth={1.75} />
                <span>
                  目标分支为 <strong>{selectedSource.branch}</strong>。
                </span>
              </div>
            )}
            {kind === "plugin" && (
              <p className="market-muted">
                待发布的插件源码需包含 vendor/modules.txt。
              </p>
            )}
          </div>
        )}

        {step === 3 && (
          <div className="market-publish-step">
            {busy && !preview && <Skeleton lines={8} />}
            {preview && <PublishPreviewPanel preview={preview} />}
            {plan && (
              <section className="market-plan-summary">
                <h3>计划结果</h3>
                <div className="market-plan-counts">
                  <Badge tone={plan.items.length ? "info" : "muted"}>{plan.items.length} 个动作</Badge>
                  <Badge tone={conflictCount(plan) ? "err" : "ok"}>{conflictCount(plan)} 个冲突</Badge>
                  <Badge tone={missingPermissions(plan).length ? "warn" : "ok"}>
                    {missingPermissions(plan).length} 个缺失权限
                  </Badge>
                </div>
                {plan.items.flatMap(item => item.conflicts.map(conflict => (
                  <p className="market-error-text" key={item.entry.entryId + conflict.code}>
                    {conflict.message}
                  </p>
                )))}
                {missingPermissions(plan).map(permission => (
                  <p className="market-error-text" key={permission}>{permission}</p>
                ))}
                {missingPluginVendor && (
                  <p className="market-error-text" role="alert">
                    缺少 vendor/，请先运行 go mod vendor
                  </p>
                )}
              </section>
            )}
          </div>
        )}

        {error && <p className="market-error-text" role="alert">{error}</p>}
      </div>
    </Dialog>
  );
}
