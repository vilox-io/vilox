import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import { Modal } from "../components/ui";
import type { Workspace } from "../generated/protocol";
import type { Perform } from "../types";

export function WorkspaceManagement({ current, online, perform }: {
  current?: Workspace;
  online: boolean;
  perform: Perform;
}) {
  const { workspaces, workspace, busy, refresh, chooseWorkspace } = useStudio();
  const [targetId, setTargetId] = useState("");
  const [review, setReview] = useState<Workspace | null>(null);
  const [merging, setMerging] = useState(false);
  const [showRetired, setShowRetired] = useState(false);
  const [records, setRecords] = useState<Workspace[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const readRevision = useRef(0);
  useEffect(() => () => { readRevision.current++; }, []);
  const targets = workspaces.filter(item => item.workspaceId !== workspace);
  const target = targets.find(item => item.workspaceId === targetId);
  const retired = records?.filter(item => item.retiredInto !== undefined);
  const disabled = !online || busy || merging || loading;

  async function readRegistrations() {
    const own = ++readRevision.current;
    setLoading(true);
    setError("");
    try {
      // Reuse the Studio snapshot owner for active choices before reading the
      // explicit inventory that also includes retired registrations.
      if (!await refresh([])) throw new Error("工作区快照未确认，请重新核对。");
      const values = await call("workspace.list", "", { includeRetired: true });
      if (own === readRevision.current) setRecords(values);
    } catch (failure) {
      if (own === readRevision.current) setError(failure instanceof Error ? failure.message : "工作区登记读取失败。");
    } finally {
      if (own === readRevision.current) setLoading(false);
    }
  }

  async function mergeRegistration() {
    if (!current || !review || disabled) return;
    const targetWorkspaceId = review.workspaceId;
    setMerging(true);
    const result = await perform(
      () => call("workspace.retire", current.workspaceId, { targetWorkspaceId }),
      "工作区已归并。",
    );
    setMerging(false);
    if (result) {
      // perform first confirms the write and refreshes the original workspace;
      // switching explicitly starts the existing target snapshot lifecycle.
      chooseWorkspace(targetWorkspaceId);
    }
  }

  return <section aria-label="整理工作区">
    <h3>整理工作区</h3>
    <p>将已结束的临时工作区归入长期项目，从日常选择列表中收起。</p>
    <p>历史报告保留原归属，文件保留原位置。归并前请先将仍需使用的用例整理到目标项目。</p>
    <p><a href="#/devices">选择真机或模拟器</a></p>
    <button disabled={disabled} onClick={() => void readRegistrations()}>
      {loading ? "正在刷新…" : "刷新工作区"}
    </button>
    {error && <p role="alert">{error}</p>}
    {current && <>
      <label>
        将“{current.name}”归入
        <select value={targetId} disabled={disabled} onChange={event => setTargetId(event.target.value)}>
          <option value="">选择一个活跃目标工作区</option>
          {targets.map(item => <option key={item.workspaceId} value={item.workspaceId}>{item.name} · {item.root}</option>)}
        </select>
      </label>
      {!targets.length && <p className="muted">没有其他活跃工作区可作为目标。</p>}
      <button disabled={disabled || !target} onClick={() => setReview(target ?? null)}>归并当前工作区…</button>
    </>}
    <button disabled={disabled} aria-expanded={showRetired} onClick={() => {
      setShowRetired(!showRetired);
      if (!showRetired) void readRegistrations();
    }}>{showRetired ? "收起已合并记录" : "查看已合并记录"}</button>
    {showRetired && records && !error && <>
      <h4>已归并工作区</h4>
      {!retired?.length && <p className="muted">尚无已归并工作区。</p>}
      <ul>{retired?.map(item => {
        const destination = records.find(value => value.workspaceId === item.retiredInto);
        return <li key={item.workspaceId}>
          <strong>{item.name}</strong> → {destination && <strong>{destination.name} </strong>}<code>{item.retiredInto}</code>
          <p className="muted">原工作区：<code>{item.workspaceId}</code> · 原目录：{item.root}</p>
          <p className="muted">原封存报告保留在此工作区，不计作目标工作区的新报告。</p>
        </li>;
      })}</ul>
    </>}
    {review && current && <Modal title="确认归并工作区" close={() => { if (!merging) setReview(null); }}>
      <p>将“{current.name}”归入“{review.name}”，完成后切换到目标工作区。</p>
      <p>原登记：<code>{current.workspaceId}</code> · {current.root}</p>
      <p>目标登记：<code>{review.workspaceId}</code> · {review.root}</p>
      <p>历史报告保留原归属，文件保留原位置。</p>
      <button className="primary" disabled={disabled} onClick={() => void mergeRegistration()}>{merging ? "正在归并…" : "确认归并并切换"}</button>
      <button disabled={merging} onClick={() => setReview(null)}>取消</button>
    </Modal>}
  </section>;
}
