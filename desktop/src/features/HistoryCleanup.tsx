import { useEffect, useState } from "react";
import { call } from "../bridge";
import { Modal } from "../components/ui";
import type { StudioCollection, StudioHistoryDeletion, StudioRejectedDocument, StudioHistoryBlockersPage } from "../generated/protocol";

const labels: Record<StudioCollection, string> = { runs: "运行", drafts: "草稿", versions: "冻结版本", sessions: "网络会话" };
type Rejected = StudioRejectedDocument & { collection: StudioCollection };

export function HistoryCleanup({ workspace, documents, disabled, perform, reload }: {
  workspace: string;
  documents: Rejected[];
  disabled: boolean;
  reload: () => Promise<boolean>;
  perform: <T>(fn: () => Promise<T>, message?: string) => Promise<T | undefined>;
}) {
  const [inspecting, setInspecting] = useState<Rejected | null>(null);
  const [checking, setChecking] = useState(false);
  const [review, setReview] = useState<StudioHistoryDeletion[] | null>(null);
  const deletable = documents.filter(document => document.deletable).slice(0, 100);
  return <section aria-label="无法读取的历史记录">
    <h3>无法读取的历史记录</h3>
    <p>已载入 {documents.length} 条不符合当前格式的历史记录。仅可清理已停止且未占用本地资源的记录；未解决的外部资源保留在资源账本中。</p>
    <details>
      <summary>查看记录 ID 与错误码</summary>
      <ul>{documents.map(document => <li key={document.collection + ":" + document.documentId}>
        {labels[document.collection]} · <code>{document.documentId}</code> · <code>{document.code}</code>
        {document.blockedReason && <> · <code>{document.blockedReason}</code></>}
      </li>)}</ul>
    </details>
    <button disabled={disabled || checking || !deletable.length} onClick={() => setReview(deletable.map(({ collection, documentId, revision }) => ({ collection, documentId, revision })))}>
      清理已载入的不兼容记录（{deletable.length} 条）
    </button>
    <button disabled={disabled || checking} onClick={() => {
      setChecking(true);
      void reload().finally(() => setChecking(false));
    }}>{checking ? "正在核对…" : "重新核对清理资格"}</button>
    {documents.some(document => !document.deletable) && <p>仍有当前执行或本地资源占用的记录无法删除；网络会话仍按完整资源引用核对。历史清理不会归还资源，外部未解决事实可在“查看资源账本”继续查看。</p>}
    {documents.length > 0 && <details>
      <summary>定位当前资源引用</summary>
      <ul>{documents.map(document => <li key={document.collection + ":" + document.documentId}>
        <code>{document.documentId}</code> <button disabled={disabled} onClick={() => setInspecting(document)}>查看当前资源</button>
      </li>)}</ul>
    </details>}
    {inspecting && <HistoryBlockerView key={inspecting.collection + ":" + inspecting.documentId} workspace={workspace} document={inspecting} close={() => setInspecting(null)} />}
    {review && <Modal title="永久删除不兼容历史记录" close={() => setReview(null)}>
      <p>将永久删除当前工作区中下列 {review.length} 条不兼容记录，无法撤销。关联输入、运行报告、证据和资源原样保留。清理运行历史不会归还资源或改变外部未知结果；仍可从“查看资源账本”查看原未解决事实。执行引擎会再次核对记录版本与本地执行拥有权，网络会话仍核对完整资源引用；任一记录变化或不满足清理资格时，整批不删除。</p>
      <ul>{review.map(document => <li key={document.collection + ":" + document.documentId}>
        {labels[document.collection]} · <code>{document.documentId}</code> · 版本 {document.revision}
      </li>)}</ul>
      <button disabled={disabled} onClick={() => void perform(
        () => call("studio.history.delete", workspace, { documents: review }),
        `已永久删除 ${review.length} 条不兼容历史记录。`,
      ).then(result => { if (result) setReview(null); })}>确认永久删除这 {review.length} 条记录</button>
      <button disabled={disabled} onClick={() => setReview(null)}>取消</button>
    </Modal>}
  </section>;
}

function HistoryBlockerView({ workspace, document, close }: { workspace: string; document: Rejected; close: () => void }) {
  const [page, setPage] = useState<StudioHistoryBlockersPage | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  async function load(cursor?: string) {
    setLoading(true); setError("");
    try {
      setPage(await call("studio.history.blockers", workspace, { collection: document.collection, documentId: document.documentId, ...(cursor ? { cursor } : {}) }));
    } catch (error) {
      setError(error instanceof Error ? error.message : "当前资源引用读取失败。");
    } finally { setLoading(false); }
  }
  useEffect(() => { void load(); }, [workspace, document.collection, document.documentId]);
  const blockers = page ? [...page.registryBlockers, ...page.blockers] : [];
  return <Modal title="当前资源引用" close={close}>
    <p><code>{document.documentId}</code>；这些事实仅用于定位原资源，不会归还资源或改变历史格式。</p>
    {error && <p role="alert">{error}</p>}
    {page && <>
      <p>资源账本快照 {page.asOf}，历史记录版本 {page.revision}。执行与会话注册事实另行即时读取。</p>
      {!blockers.length && <p>本页未发现当前资源引用；删除前仍会重新核对。</p>}
      <ul>{blockers.map((item, index) => <li key={index}>
        <code>{item.kind}</code> · <code>{item.documentId}</code>
        <p>工作区：{item.workspaceId || "全局资源"}{item.deviceId && <> · 设备：<code>{item.deviceId}</code></>}</p>
        <p>实际匹配：<code>{item.matchedOwnerId}</code>{item.referencePath && <> · 字段：<code>{item.referencePath}</code></>}</p>
        {(item.ownerScope || item.ownerId) && <p>拥有者：{item.ownerScope} · <code>{item.ownerId}</code></p>}
        {(item.currentStatus || item.resourceKind) && <p>当前记录：{item.resourceKind} · {item.currentStatus}</p>}
      </li>)}</ul>
    </>}
    <button disabled={loading} onClick={() => void load()}>{loading ? "正在读取…" : "重新读取首页"}</button>
    {page?.nextCursor && <button disabled={loading || !!error} onClick={() => void load(page.nextCursor)}>下一页资源引用</button>}
  </Modal>;
}
