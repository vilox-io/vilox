import { useEffect, useRef, useState } from "react";
import { ArchiveRestore, RefreshCw, Smartphone } from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { Workspace } from "../generated/protocol";
import type { Perform } from "../types";
import { Button, Dialog, EmptyState, Field, toast } from "../ui";

export function WorkspaceManagement({
  current,
  online,
  perform,
}: {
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
  useEffect(
    () => () => {
      readRevision.current++;
    },
    [],
  );
  const targets = workspaces.filter((item) => item.workspaceId !== workspace);
  const target = targets.find((item) => item.workspaceId === targetId);
  const retired = records?.filter((item) => item.retiredInto !== undefined);
  const disabled = !online || busy || merging || loading;

  async function readRegistrations() {
    const own = ++readRevision.current;
    setLoading(true);
    setError("");
    try {
      // Reuse the Studio snapshot owner for active choices before reading the
      // explicit inventory that also includes retired registrations.
      if (!(await refresh([])))
        throw new Error("工作区快照未确认，请重新核对。");
      const values = await call("workspace.list", "", { includeRetired: true });
      if (own === readRevision.current) setRecords(values);
    } catch (failure) {
      if (own === readRevision.current)
        setError(
          failure instanceof Error ? failure.message : "工作区登记读取失败。",
        );
    } finally {
      if (own === readRevision.current) setLoading(false);
    }
  }

  async function mergeRegistration() {
    if (!current || !review || disabled) return;
    const targetWorkspaceId = review.workspaceId;
    setMerging(true);
    const result = await perform(() =>
      call("workspace.retire", current.workspaceId, { targetWorkspaceId }),
    );
    setMerging(false);
    if (result) {
      toast("工作区已归并", "ok");
      // perform first confirms the write and refreshes the original workspace;
      // switching explicitly starts the existing target snapshot lifecycle.
      chooseWorkspace(targetWorkspaceId);
    }
  }

  return (
    <section
      className="settings-section settings-workspaces"
      aria-label="整理项目"
    >
      <div className="settings-section-head">
        <div>
          <h3>整理项目</h3>
          <p className="settings-note">
            把已结束的临时项目并入长期项目，文件与历史报告保留在来源项目。
          </p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={disabled}
          onClick={() => void readRegistrations()}
        >
          {loading ? "正在刷新" : "刷新"}
        </Button>
      </div>
      {error && (
        <p className="settings-error" role="alert">
          {error}
        </p>
      )}
      {current && (
        <>
          <Field
            label="合并到"
            hint="选择另一个活跃项目；完成后切换到目标项目。"
          >
            <select
              value={targetId}
              disabled={disabled}
              onChange={(event) => setTargetId(event.target.value)}
            >
              <option value="">选择目标项目</option>
              {targets.map((item) => (
                <option key={item.workspaceId} value={item.workspaceId}>
                  {item.name} · {item.root}
                </option>
              ))}
            </select>
          </Field>
          {!targets.length && (
            <p className="settings-note">没有其他活跃项目可作为目标。</p>
          )}
          <div className="settings-actions">
            <Button
              variant="secondary"
              icon={<ArchiveRestore size={16} strokeWidth={1.75} />}
              disabled={disabled || !target}
              onClick={() => setReview(target ?? null)}
            >
              合并当前项目
            </Button>
            <Button
              variant="ghost"
              icon={<Smartphone size={16} strokeWidth={1.75} />}
              onClick={() => {
                window.location.hash = "#/devices";
              }}
            >
              选择设备
            </Button>
          </div>
        </>
      )}
      <div className="settings-actions">
        <Button
          variant="ghost"
          size="sm"
          disabled={disabled}
          aria-expanded={showRetired}
          onClick={() => {
            setShowRetired(!showRetired);
            if (!showRetired) void readRegistrations();
          }}
        >
          {showRetired ? "收起已合并项目" : "查看已合并项目"}
        </Button>
      </div>
      {showRetired && records && !error && (
        <div className="settings-history">
          <h4>已合并项目</h4>
          {!retired?.length ? (
            <EmptyState
              icon={<ArchiveRestore size={32} strokeWidth={1.75} />}
              title="没有已合并项目"
              description="合并后的来源项目会显示在这里。"
            />
          ) : (
            <ul>
              {retired.map((item) => {
                const destination = records.find(
                  (value) => value.workspaceId === item.retiredInto,
                );
                return (
                  <li key={item.workspaceId}>
                    <div>
                      <strong>{item.name}</strong>
                      <span>
                        合并到 {destination?.name ?? item.retiredInto}
                      </span>
                    </div>
                    <code>{item.root}</code>
                    <small>历史报告保留在来源项目。</small>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
      {review && current && (
        <Dialog
          open
          title="确认合并项目"
          onClose={() => {
            if (!merging) setReview(null);
          }}
          footer={
            <>
              <Button
                variant="secondary"
                disabled={merging}
                onClick={() => setReview(null)}
              >
                取消
              </Button>
              <Button
                variant="primary"
                disabled={disabled}
                onClick={() => void mergeRegistration()}
              >
                {merging ? "正在合并" : "合并并切换"}
              </Button>
            </>
          }
        >
          <dl className="settings-confirm-list">
            <div>
              <dt>来源</dt>
              <dd>
                {current.name} · <code>{current.workspaceId}</code>
              </dd>
            </div>
            <div>
              <dt>目标</dt>
              <dd>
                {review.name} · <code>{review.workspaceId}</code>
              </dd>
            </div>
            <div>
              <dt>目录</dt>
              <dd>{current.root}</dd>
            </div>
          </dl>
          <p className="settings-note">历史报告保留在来源项目，文件不移动。</p>
        </Dialog>
      )}
    </section>
  );
}
