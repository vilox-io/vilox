import { useEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, Check, FileCode2, GitBranch, Package, Upload } from "lucide-react";
import type { CaseReferenceChanges, CatalogEntryRef, CatalogPlan, CatalogSourceInfo, PublishPreview, PublishResult } from "../../generated/protocol";
import { call, outcomeUnknown } from "../../bridge";
import { Badge, Button, Dialog, Field, Input, Skeleton } from "../../ui";
import {
  applyMarketPlan,
  entryKey,
  getBoundCaseSourceId,
  listCatalogSources,
  listMarketEntries,
  listWorkspaceCasePackages,
  planPublish,
  publishSourcesForKind,
  type MarketEntryDetail,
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
  const changed = preview.files.filter(file => file.change !== "unchanged");
  const images = changed.filter(file => file.path.includes("/references/") && file.path.endsWith(".png"));
  return (
    <div className="market-publish-preview">
      <section className="market-publish-preview-section">
        <h3>目标源</h3>
        <dl className="market-definition-list">
          <div><dt>来源</dt><dd>{preview.targetSource.sourceId}</dd></div>
          <div><dt>仓库</dt><dd><code>{preview.targetSource.repository}</code>（#{preview.projectId}）</dd></div>
          <div><dt>分支</dt><dd>{preview.targetSource.branch}</dd></div>
          <div><dt>写入方式</dt><dd>{preview.writeMode === "direct" ? "直推" : "合并请求 · " + preview.commitBranch}</dd></div>
          <div><dt>发布者</dt><dd>{preview.writer.name}（#{preview.writer.id}）{preview.writer.email}</dd></div>
          <div><dt>分支基线</dt><dd><code>{preview.baseCommit}</code></dd></div>
          <div><dt>清单</dt><dd><code>{preview.targetSource.manifestPath}</code></dd></div>
        </dl>
      </section>
      {Boolean(preview.authorConfirmations?.length) && (
        <section className="market-publish-preview-section" role="alert">
          <h3>请作者处理后重新预览</h3>
          {preview.authorConfirmations?.map((issue, index) => (
            <p key={index}><code>{issue.file}:{issue.line}</code> · {issue.reason}</p>
          ))}
        </section>
      )}
      <section className="market-publish-preview-section">
        <h3>待提交 {changed.length} 个文件{images.length > 0 && ` · 参考图变更 ${images.length} 张`}</h3>
        {changed.length < preview.files.length && (
          <p className="market-muted">与目标分支一致的 {preview.files.length - changed.length} 个文件已排除。</p>
        )}
        <ul className="market-file-list">
          {changed.map(file => (
            <li key={file.path}>
              <Badge tone={file.change === "add" ? "ok" : file.change === "delete" ? "err" : "warn"}>
                {file.change === "add" ? "新增" : file.change === "delete" ? "删除" : "修改"}
              </Badge>
              <details>
                <summary><code>{file.path}</code></summary>
                {file.lastCommitId && <p>原文件提交 <code>{file.lastCommitId}</code></p>}
                {file.contentDigest && <p>待发内容 <code>{file.contentDigest}</code></p>}
              </details>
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

function ReceiptLookup({ workspace, sourceId, storageKey }: {
  workspace: string;
  sourceId: string;
  storageKey: string;
}) {
  const [reference, setReference] = useState(() => {
    try {
      return sessionStorage.getItem(storageKey) ?? "";
    } catch {
      return "";
    }
  });
  const [result, setResult] = useState<PublishResult>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const value = reference.trim();
  const isMR = /^!?[1-9]\d*$/.test(value);
  const isCommit = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(value);

  async function lookup() {
    if (busy || !(isMR || isCommit)) return;
    setBusy(true);
    setError("");
    setResult(undefined);
    try {
      const params = isCommit
        ? { sourceId, commit: value }
        : { sourceId, mergeRequest: value.replace(/^!/, "") };
      setResult(await call("catalog.publishStatus", workspace, params));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "无法读取发布状态");
    } finally {
      setBusy(false);
    }
  }

  return (
    <details className="market-receipt">
      <summary>查询发布状态</summary>
      <Field label="目标仓库的合并请求编号或完整提交 SHA">
        <Input value={reference} disabled={busy} placeholder="!123 或提交 SHA" onChange={event => {
          setReference(event.target.value);
          setResult(undefined);
          setError("");
        }} />
      </Field>
      <Button size="sm" disabled={busy || !(isMR || isCommit)} onClick={() => void lookup()}>
        {busy ? "查询中…" : "查询回执"}
      </Button>
      {result && <p role="status">
        {{ draft: "尚未合入目标分支", merged: "已合入目标分支", closed: "合并请求已关闭", partial: "部分提交", unknown: "发布结果待核实" }[result.status]}
        {result.commit && <code> · {result.commit.slice(0, 10)}</code>}
      </p>}
      {error && <p className="market-error-text" role="alert">{error}</p>}
    </details>
  );
}

export function PublishWizard({
  initialPackage,
  initialKind,
  workspace,
  online,
  onClose,
  onPublished,
}: {
  workspace: string;
  online: boolean;
  onClose: () => void;
  initialPackage?: string;
  initialKind?: PublishType;
  onPublished: (result: PublishResult) => void;
}) {
  const [step, setStep] = useState(1);
  const [kind, setKind] = useState<PublishType>(initialKind ?? "case");
  const [selection, setSelection] = useState(initialPackage ?? "");
  const [sourceId, setSourceId] = useState("");
  const [contents, setContents] = useState<{
    entries: MarketEntryDetail[];
    workspaceCases: WorkspaceCasePackage[];
    sources: CatalogSourceInfo[];
    boundCaseSourceId: string;
  }>();
  const [entriesError, setEntriesError] = useState("");
  const entriesLoading = !contents && !entriesError;
  const { entries = [], workspaceCases = [], sources = [], boundCaseSourceId = "" } = contents ?? {};
  const [plan, setPlan] = useState<CatalogPlan>();
  const [imageChanges, setImageChanges] = useState<CaseReferenceChanges[]>();
  const [comparing, setComparing] = useState(false);
  const preview = plan?.publishPreview;
  const [partial, setPartial] = useState<PublishResult>();
  const pending = useRef<Promise<unknown> | null>(null);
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
  const publishSources = publishSourcesForKind(sources, kind);
  const selectedSource = publishSources.find(source => source.sourceId === sourceId)
    ?? publishSources.find(source => source.sourceId === catalogEntry?.sourceId)
    ?? publishSources.find(source => kind === "case" && source.sourceId === boundCaseSourceId)
    ?? (publishSources.length === 1 ? publishSources[0] : undefined);
  const missingPluginVendor = Boolean(
    kind === "plugin"
    && preview
    && !preview.files.some(file => file.path === preview.targetSource.manifestPath.replace(/plugin\.json$/, "vendor/modules.txt")),
  );
  const receiptKey = JSON.stringify(["vilox:publish", workspace, selectedSource?.repository, selectedSource?.ref, kind, selectedEntry?.entryId]);
  const blockers = conflictCount(plan) + missingPermissions(plan).length;
  const canPreview = Boolean(selectedEntry && selectedSource && workspace && online);
  const submitting = busy && step === 3;
  const submitBlocker = !online ? "引擎未连接"
    : preview?.files.every(file => file.change === "unchanged") ? "内容已与目标分支一致"
    : preview?.authorConfirmations?.length ? "需要作者处理确认项"
    : missingPluginVendor ? "缺少 vendor/，请先运行 go mod vendor"
    : blockers ? "发布计划存在阻断项"
    : undefined;

  useEffect(() => {
    let active = true;
    void Promise.all([
      kind === "case" ? listWorkspaceCasePackages(workspace) : [],
      kind === "case" ? [] : listMarketEntries(kind, "", workspace),
      listCatalogSources(workspace),
      kind === "case" ? getBoundCaseSourceId(workspace) : "",
    ]).then(([workspaceCases, entries, sources, boundCaseSourceId]) => {
      if (active) setContents({ workspaceCases, entries, sources, boundCaseSourceId });
    }).catch(cause => {
      if (active) setEntriesError(cause instanceof Error ? cause.message : "读取发布内容失败");
    });
    return () => {
      active = false;
      pending.current = null;
    };
  }, [kind, workspace]);

  function invalidatePreview() {
    pending.current = null;
    setBusy(false);
    setPlan(undefined);
    setError("");
  }

  function changeTarget(sourceId: string) {
    invalidatePreview();
    setSourceId(sourceId);
    setImageChanges(undefined);
    setComparing(false);
  }

  async function compareReferences() {
    if (!selectedSource || pending.current) return;
    setComparing(true);
    setImageChanges(undefined);
    setError("");
    const request = call("catalog.referenceChanges", workspace, { sourceId: selectedSource.sourceId });
    pending.current = request;
    try {
      const changed = await request;
      if (pending.current === request) setImageChanges(changed);
    } catch (cause) {
      if (pending.current === request) setError(cause instanceof Error ? cause.message : "检查参考图变更失败");
    } finally {
      if (pending.current === request) {
        pending.current = null;
        setComparing(false);
      }
    }
  }

  function chooseKind(next: PublishType) {
    if (next === kind) return;
    changeTarget("");
    setContents(undefined);
    setEntriesError("");
    setKind(next);
    setSelection("");
  }

  function close() {
    if (step === 3 && pending.current) return;
    pending.current = null;
    onClose();
  }

  async function loadPreview() {
    if (pending.current || !canPreview || !selectedEntry || !selectedSource) return;
    setBusy(true);
    setError("");
    const request = planPublish(workspace, selectedEntry, selectedSource.sourceId);
    pending.current = request;
    try {
      const nextPlan = await request;
      if (pending.current !== request) return;
      if (!nextPlan.publishPreview) throw new Error("Engine 未返回发布预览");
      setPlan(nextPlan);
      setStep(3);
    } catch (cause) {
      if (pending.current === request) setError(cause instanceof Error ? cause.message : "读取发布预览失败");
    } finally {
      if (pending.current === request) {
        pending.current = null;
        setBusy(false);
      }
    }
  }

  async function submit() {
    if (pending.current || !plan || !preview || submitBlocker || partial) return;
    setBusy(true);
    setError("");
    const request = applyMarketPlan(workspace, plan);
    pending.current = request;
    let receipt: PublishResult;
    try {
      const result = await request;
      if (pending.current !== request) return;
      if (!result.publishResult) throw new Error("Engine 未返回发布结果");
      receipt = result.publishResult;
    } catch (cause) {
      if (pending.current !== request) return;
      const message = cause instanceof Error ? cause.message : "提交发布失败";
      if (!outcomeUnknown(cause)) {
        invalidatePreview();
        setStep(2);
        setError(message);
        return;
      }
      receipt = { status: "unknown", error: message };
    }
    const reference = receipt.mergeRequest ? "!" + receipt.mergeRequest : receipt.commit;
    if (reference) {
      try {
        sessionStorage.setItem(receiptKey, reference);
      } catch {
        // A storage restriction must not turn a completed remote write into a failed submission.
      }
    }
    if (receipt.status === "partial" || receipt.status === "unknown") {
      pending.current = null;
      setBusy(false);
      setPartial(receipt);
      return;
    }
    onPublished(receipt);
  }

  return (
    <Dialog
      open
      closeDisabledReason={submitting ? "正在提交发布" : undefined}
      onClose={close}
      title="发布到市场"
      footer={
        <>
          <Button variant="ghost" disabled={submitting} onClick={close}>{partial ? "关闭" : "取消"}</Button>
          {step > 1 && !partial && (
            <Button
              variant="secondary"
              icon={<ArrowLeft size={15} strokeWidth={1.75} />}
              disabled={busy}
              onClick={() => {
                invalidatePreview();
                setComparing(false);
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
              disabledReason={entriesLoading ? "正在读取发布内容" : entriesError || (!selectedEntry ? "先选择要发布的内容" : undefined)}
              onClick={() => setStep(2)}
            >
              下一步
            </Button>
          )}
          {step === 2 && (
            <Button
              variant="primary"
              icon={<ArrowRight size={15} strokeWidth={1.75} />}
              disabled={busy || comparing || !canPreview}
              disabledReason={!workspace ? "未选择应用" : !online ? "引擎未连接" : undefined}
              onClick={() => void loadPreview()}
            >
              {busy ? "生成预览…" : "生成预览"}
            </Button>
          )}
          {step === 3 && !partial && (
            <Button
              variant="primary"
              icon={<Upload size={15} strokeWidth={1.75} />}
              disabled={busy || !preview || Boolean(submitBlocker)}
              disabledReason={submitBlocker}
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
                      aria-pressed={kind === option.id}
                      autoFocus={kind === option.id}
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
                          if (selection === entryKey(item.entry)) return;
                          setSelection(entryKey(item.entry));
                          changeTarget(item.entry.sourceId);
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
                value={selectedSource?.sourceId ?? ""}
                onChange={event => {
                  changeTarget(event.target.value);
                }}
              >
                {!selectedSource && <option value="">选择发布目标</option>}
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
                  目标分支为 <strong>{selectedSource.ref}</strong>。
                </span>
              </div>
            )}
            {kind === "case" && selectedSource && (
              <section className="market-reference-diff">
                <div>
                  <Button size="sm" variant="secondary" onClick={() => void compareReferences()}
                    disabled={!online || busy || comparing}>
                    {comparing ? "正在对照目录…" : "检查所有用例包的参考图变更"}
                  </Button>
                </div>
                {imageChanges && (
                  <p className="market-muted" role="status">
                    {imageChanges.length
                      ? `${imageChanges.length} 个用例包有差异或需要核对，选择包后可生成发布预览。`
                      : "本地用例包的参考图与目标源一致。"}
                  </p>
                )}
                {imageChanges?.map(item => (
                  <details key={item.packageId}>
                    <summary>{item.packageId} · {item.problem ? "需核对" :
                      `新增 ${item.added.length} · 修改 ${item.modified.length} · 本地缺失 ${item.missingLocal.length}`}</summary>
                    {item.problem && <p className="market-error-text">{item.problem}</p>}
                    {item.added.map(file => <p key={file}>新增 <code>{file}</code></p>)}
                    {item.modified.map(file => <p key={file}>修改 <code>{file}</code></p>)}
                    {item.missingLocal.map(file => <p key={file}>本地缺失 <code>{file}</code></p>)}
                    {!item.problem && (item.added.length || item.modified.length) > 0 && (
                      <Button size="sm" variant="ghost" disabled={busy || item.packageId === selection}
                        onClick={() => setSelection(item.packageId)}>
                        {item.packageId === selection ? "当前选择" : "选择此包"}
                      </Button>
                    )}
                  </details>
                ))}
              </section>
            )}
            {selectedSource && (
              <ReceiptLookup key={receiptKey} workspace={workspace} sourceId={selectedSource.sourceId} storageKey={receiptKey} />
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
            {partial && (
              <section className="market-publish-preview-section" role="alert">
                <h3>{partial.status === "unknown" ? "发布回执缺失，请先核对远端状态" :
                  partial.failedAction === "mergeRequest" ? "已提交，创建合并请求失败" : "已建分支，提交失败"}</h3>
                {partial.branch && <p>分支 <code>{partial.branch}</code></p>}
                {partial.commit && <p>提交 <code>{partial.commit}</code></p>}
                <p>{partial.error}</p>
                <p>{partial.branch ? "请在仓库中核对并继续处理该分支。" : "请在下方预览所列的目标仓库核对提交和合并请求。"}</p>
              </section>
            )}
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
