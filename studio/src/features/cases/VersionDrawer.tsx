import { useEffect, useState } from "react";
import { FileClock, RefreshCw } from "lucide-react";
import { Button, Drawer, EmptyState, Skeleton } from "../../ui";
import { CaseVersionDiff } from "../CaseIterationDiff";
import { caseApi, type CaseHistorySource, type CaseHistoryVersion } from "./api";

export function VersionDrawer({
  open,
  onClose,
  workspace,
  path,
  source,
  online,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  source: string;
  online: boolean;
}) {
  const [versions, setVersions] = useState<CaseHistoryVersion[]>([]);
  const [versionSource, setVersionSource] = useState<CaseHistorySource>();
  const [selectedCommit, setSelectedCommit] = useState("");
  const [loading, setLoading] = useState(false);
  const [sourceLoading, setSourceLoading] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setVersions([]);
    setVersionSource(undefined);
    setSelectedCommit("");
    setLoaded(false);
    setError("");
  }, [open, path]);

  async function loadVersions() {
    if (!online || loading) return;
    setLoading(true);
    setError("");
    setVersionSource(undefined);
    setSelectedCommit("");
    try {
      const result = await caseApi.history(workspace, path);
      setVersions(result.versions);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取文件历史失败");
      setVersions([]);
    } finally {
      setLoaded(true);
      setLoading(false);
    }
  }

  async function read(version: CaseHistoryVersion) {
    if (sourceLoading) return;
    setSelectedCommit(version.commit);
    setSourceLoading(true);
    setError("");
    try {
      setVersionSource(await caseApi.history(workspace, path, version.commit));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取历史版本失败");
      setVersionSource(undefined);
    } finally {
      setSourceLoading(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="版本对比"
      width={760}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={onClose}>关闭</Button>
          {versions.length > 0 && (
            <Button
              variant="primary"
              icon={<RefreshCw size={16} strokeWidth={1.75} />}
              disabled={!online || loading}
              disabledReason={!online ? "引擎未连接" : undefined}
              onClick={() => void loadVersions()}
            >{loading ? "读取中…" : "刷新历史"}</Button>
          )}
        </>
      }
    >
      <div className="case-drawer-stack">
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {loading && <Skeleton lines={5} />}
        {!loading && !versions.length && !error && (
          <EmptyState
            icon={<FileClock size={32} strokeWidth={1.75} />}
            title={loaded ? "这个文件没有提交历史" : "还没有读取文件历史"}
            description={loaded ? "当前工作区的 git 历史里没有这个用例的提交记录。" : "从当前工作区的 git 历史读取这个用例的提交记录，再与当前内容比较。"}
            action={<Button variant="secondary" size="sm" disabled={!online} onClick={() => void loadVersions()}>{loaded ? "重新读取" : "读取文件历史"}</Button>}
          />
        )}
        {versions.length > 0 && (
          <div className="case-history-list" role="list">
            {versions.map(version => (
              <button
                type="button"
                role="listitem"
                key={version.commit}
                className={"case-history-item" + (selectedCommit === version.commit ? " is-selected" : "")}
                onClick={() => void read(version)}
              >
                <span>
                  <strong>{version.message || "（无提交信息）"}</strong>
                  <small>{version.author} · {version.date}</small>
                </span>
                <code>{version.commit.slice(0, 10)}</code>
              </button>
            ))}
          </div>
        )}
        {sourceLoading && <Skeleton lines={8} />}
        {versionSource && (
          <>
            <p className="case-muted-line">
              比较 提交 {versionSource.commit.slice(0, 10)}
            </p>
            <CaseVersionDiff current={source} previous={versionSource.source} previousLabel="历史" currentLabel="当前" />
          </>
        )}
      </div>
    </Drawer>
  );
}
