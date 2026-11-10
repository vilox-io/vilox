import { useEffect, useState } from "react";
import { call } from "../bridge";
import { Modal } from "../components/ui";
import type { StudioResourcesPage } from "../generated/protocol";

// This workspace entry stays reachable even when all Run/history rows are gone.
export function ResourceLedger({ workspace, disabled }: { workspace: string; disabled: boolean }) {
  const [open, setOpen] = useState(false);
  return <>
    <button className="subtle" disabled={disabled || !workspace} onClick={() => setOpen(true)}>查看资源账本</button>
    {open && <ResourceLedgerView workspace={workspace} close={() => setOpen(false)} />}
  </>;
}

function ResourceLedgerView({ workspace, close }: { workspace: string; close: () => void }) {
  const [page, setPage] = useState<StudioResourcesPage | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  async function load(cursor?: string) {
    setLoading(true); setError("");
    try {
      setPage(await call("studio.resources.page", workspace, { ...(cursor ? { cursor } : {}) }));
    } catch (error) {
      setError(error instanceof Error ? error.message : "资源账本读取失败。");
    } finally { setLoading(false); }
  }
  useEffect(() => { void load(); }, [workspace]);
  return <Modal title="当前资源账本" close={close}>
    <p>直接读取当前工作区的资源记录，保留原未解决与已关闭事实。删除运行历史不会归还资源，也不会改变原未知结果。此处只读。每页独立读取当前事实，新记录请重新读取首页。</p>
    {error && <p role="alert">{error}</p>}
    {page && <>
      <p>工作区 <code>{page.workspaceId}</code> · 快照 {page.asOf} · 本页 {page.items.length + page.rejected.length} 条（有效 {page.items.length} 条，无效 {page.rejected.length} 条）</p>
      {!page.items.length && !page.rejected.length && <p>本页没有资源记录。</p>}
      {page.rejected.length > 0 && <section role="alert" aria-label="格式无效的资源记录">
        <p>以下原资源不符合当前格式，记录仍保留；没有补字段、推断拥有权或归还资源。可继续翻页查看其他有效记录。</p>
        <ul>{page.rejected.map(item => <li key={item.documentId}>
          <code>{item.documentId}</code> · <code>{item.code}</code>
          <p>{({ STUDIO_RESOURCE_SCHEMA_INVALID: "原记录不符合当前资源格式。", STUDIO_RESOURCE_DECODE_INVALID: "原记录无法按当前资源类型读取。", STUDIO_RESOURCE_IDENTITY_MISMATCH: "资源 ID 与原存储 ID 不一致。" })[item.code]}</p>
          <p>存储版本 {item.revision} · SHA-256 <code>{item.bodySha256}</code></p>
        </li>)}</ul>
      </section>}
      <ul>{page.items.map(({ documentId, revision, bodySha256, resource }) => <li key={documentId}>
        <strong>{resource.kind} · {resource.status}</strong> · <code>{documentId}</code>
        <p>拥有者：{resource.ownerScope} · <code>{resource.ownerId}</code>{resource.deviceId && <> · 设备：<code>{resource.deviceId}</code></>}</p>
        <p>关键资源：{resource.critical ? "是" : "否"} · 结果要求：{resource.requiredForVerdict ? "是" : "否"}</p>
        {resource.reason && <p>原因：{resource.reason}</p>}
        {resource.proofRef && <p>原证明：<code>{resource.proofRef}</code></p>}
        <details><summary>当前记录与存储指纹</summary>
          <p>存储版本 {revision} · SHA-256 <code>{bodySha256}</code></p>
          <pre>{JSON.stringify(resource, null, 2)}</pre>
        </details>
      </li>)}</ul>
    </>}
    <button disabled={loading} onClick={() => void load()}>{loading ? "正在读取…" : "重新读取首页"}</button>
    {page?.nextCursor && <button disabled={loading || !!error} onClick={() => void load(page.nextCursor)}>下一页资源</button>}
  </Modal>;
}
