import { useEffect, useRef, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  FileCode2,
  FileText,
  Folder,
  RefreshCw,
} from "lucide-react";
import { call } from "../bridge";
import type {
  WorkspaceFileContent,
  WorkspaceFileEntry,
} from "../generated/protocol";
import { Button, EmptyState } from "../ui";

function Directory({
  workspace,
  path,
  online,
  selected,
  select,
}: {
  workspace: string;
  path: string;
  online: boolean;
  selected: string;
  select: (path: string) => void;
}) {
  const [entries, setEntries] = useState<WorkspaceFileEntry[]>([]);
  const [next, setNext] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const [expanded, setExpanded] = useState<string[]>([]);
  const scope = useRef(0),
    pending = useRef(false);
  async function load(after?: string, visit = scope.current) {
    if (!online || pending.current) return;
    pending.current = true;
    setBusy(true);
    setError("");
    try {
      const page = await call("workspace.files", workspace, {
        path,
        ...(after ? { after } : {}),
        limit: 100,
      });
      if (visit !== scope.current) return;
      setEntries((previous) =>
        after ? [...previous, ...page.entries] : page.entries,
      );
      setNext(page.next);
    } catch (cause) {
      if (visit === scope.current)
        setError(cause instanceof Error ? cause.message : "目录读取失败");
    } finally {
      if (visit === scope.current) {
        pending.current = false;
        setBusy(false);
      }
    }
  }
  useEffect(() => {
    const visit = ++scope.current;
    pending.current = false;
    setEntries([]);
    setNext(undefined);
    setExpanded([]);
    if (online) void load(undefined, visit);
    return () => {
      scope.current++;
      pending.current = false;
    };
  }, [workspace, path, online, revision]);
  return (
    <>
      <ul className="file-tree" role="group" aria-label={path || "项目根目录"}>
        {entries.map((entry) => (
          <li key={entry.path}>
            {entry.kind === "directory" ? (
              <>
                <button
                  type="button"
                  disabled={!online}
                  aria-expanded={expanded.includes(entry.path)}
                  onClick={() =>
                    setExpanded((previous) =>
                      previous.includes(entry.path)
                        ? previous.filter((item) => item !== entry.path)
                        : [...previous, entry.path],
                    )
                  }
                >
                  {expanded.includes(entry.path) ? (
                    <ChevronDown size={16} strokeWidth={1.75} />
                  ) : (
                    <ChevronRight size={16} strokeWidth={1.75} />
                  )}
                  <Folder size={16} strokeWidth={1.75} />
                  <span>{entry.path.split("/").at(-1)}/</span>
                </button>
                {expanded.includes(entry.path) && (
                  <Directory
                    workspace={workspace}
                    path={entry.path}
                    online={online}
                    selected={selected}
                    select={select}
                  />
                )}
              </>
            ) : (
              <button
                type="button"
                className={selected === entry.path ? "selected" : ""}
                disabled={!online}
                title={entry.path}
                onClick={() => select(entry.path)}
              >
                <FileText size={16} strokeWidth={1.75} />
                <span>{entry.path.split("/").at(-1)}</span>
                <small>{entry.size} B</small>
              </button>
            )}
          </li>
        ))}
      </ul>
      {busy && <p role="status">正在读取目录…</p>}
      {error && (
        <p role="alert" className="warning-text">
          {error}
        </p>
      )}
      {!busy && !error && !entries.length && (
        <EmptyState
          icon={<Folder size={32} strokeWidth={1.75} />}
          title={online ? "目录为空" : "目录不可用"}
          description={
            online ? "这里还没有可读取的文件。" : "连接引擎后读取项目文件。"
          }
        />
      )}
      {next && (
        <Button
          variant="ghost"
          size="sm"
          disabled={busy || !online}
          onClick={() => void load(next)}
        >
          加载更多
        </Button>
      )}
      {!path && (
        <Button
          variant="ghost"
          size="sm"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={busy || !online}
          onClick={() => setRevision((value) => value + 1)}
        >
          刷新
        </Button>
      )}
    </>
  );
}

export function WorkspaceFiles({
  workspace,
  online,
  addEntry,
  loadDraft,
}: {
  workspace: string;
  online: boolean;
  addEntry?: (path: string) => void;
  loadDraft?: (file: WorkspaceFileContent) => void;
}) {
  const [selected, setSelected] = useState("");
  const [file, setFile] = useState<WorkspaceFileContent>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const scope = useRef(0);
  useEffect(() => {
    scope.current++;
    setSelected("");
    setFile(undefined);
    setError("");
    setBusy(false);
    return () => {
      scope.current++;
    };
  }, [workspace, online]);
  async function select(path: string) {
    const visit = ++scope.current;
    setSelected(path);
    setFile(undefined);
    setError("");
    setBusy(true);
    try {
      const value = await call("workspace.fileRead", workspace, { path });
      if (visit === scope.current) setFile(value);
    } catch (cause) {
      if (visit === scope.current)
        setError(cause instanceof Error ? cause.message : "文件读取失败");
    } finally {
      if (visit === scope.current) setBusy(false);
    }
  }
  return (
    <section aria-label="项目文件" className="workspace-files settings-files">
      <div className="workspace-files-tree">
        <h3>项目文件</h3>
        <Directory
          key={workspace}
          workspace={workspace}
          path=""
          online={online}
          selected={selected}
          select={(path) => void select(path)}
        />
      </div>
      <div className="file-preview">
        {busy && <p role="status">正在读取 {selected}…</p>}
        {error && <p role="alert">{error}</p>}
        {file && (
          <>
            <div className="file-preview-head">
              <div>
                <h3>{file.path}</h3>
                <p className="settings-note">
                  SHA-256 <code>{file.hash}</code>
                </p>
              </div>
              <FileCode2 size={16} strokeWidth={1.75} aria-hidden="true" />
            </div>
            <pre data-testid="workspace-file-source">{file.source}</pre>
            {/\.(?:ts|tsx|mts|cts)$/.test(file.path) && (
              <div className="actions">
                {addEntry && (
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={!online}
                    onClick={() => addEntry(file.path)}
                  >
                    加入收集入口
                  </Button>
                )}
                {loadDraft && (
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={!online}
                    onClick={() => loadDraft(file)}
                  >
                    另存新草稿
                  </Button>
                )}
              </div>
            )}
            <p className="settings-note">读取与编辑草稿不会覆盖项目文件。</p>
          </>
        )}
        {!file && !busy && !error && (
          <EmptyState
            icon={<FileText size={32} strokeWidth={1.75} />}
            title="选择文件查看内容"
            description="从左侧读取 TypeScript、JSON 或锁文件。"
          />
        )}
      </div>
    </section>
  );
}
