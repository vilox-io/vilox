import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type { WorkspaceFileContent, WorkspaceFileEntry } from "../generated/protocol";

function Directory({ workspace, path, online, selected, select }: {
  workspace: string; path: string; online: boolean; selected: string; select: (path: string) => void;
}) {
  const [entries, setEntries] = useState<WorkspaceFileEntry[]>([]);
  const [next, setNext] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const [expanded, setExpanded] = useState<string[]>([]);
  const scope = useRef(0), pending = useRef(false);
  async function load(after?: string, visit = scope.current) {
    if (!online || pending.current) return;
    pending.current = true; setBusy(true); setError("");
    try {
      const page = await call("workspace.files", workspace, {path, ...(after ? {after} : {}), limit:100});
      if (visit !== scope.current) return;
      setEntries(previous => after ? [...previous, ...page.entries] : page.entries);
      setNext(page.next);
    } catch (cause) { if (visit === scope.current) setError(cause instanceof Error ? cause.message : "目录读取失败"); }
    finally { if (visit === scope.current) { pending.current = false; setBusy(false); } }
  }
  useEffect(() => {
    const visit = ++scope.current;
    pending.current = false; setEntries([]); setNext(undefined); setExpanded([]);
    if (online) void load(undefined, visit);
    return () => { scope.current++; pending.current = false; };
  }, [workspace, path, online, revision]);
  return <>
    <ul className="file-tree" role="group" aria-label={path || "测试工作区根目录"}>{entries.map(entry => <li key={entry.path}>
      {entry.kind === "directory" ? <>
        <button type="button" disabled={!online} aria-expanded={expanded.includes(entry.path)} onClick={() => setExpanded(previous =>
          previous.includes(entry.path) ? previous.filter(item => item !== entry.path) : [...previous, entry.path])}>
          {expanded.includes(entry.path) ? "▾" : "▸"} {entry.path.split("/").at(-1)}/</button>
        {expanded.includes(entry.path) && <Directory workspace={workspace} path={entry.path} online={online} selected={selected} select={select} />}
      </> : <button type="button" className={selected === entry.path ? "selected" : ""} disabled={!online} title={entry.path}
        onClick={() => select(entry.path)}>{entry.path.split("/").at(-1)} <small>{entry.size} B</small></button>}
    </li>)}</ul>
    {busy && <p role="status">正在读取目录…</p>}
    {error && <p role="alert" className="warning-text">{error}</p>}
    {!busy && !error && !entries.length && online && <p className="muted">此目录没有可读取的测试文件或配置。</p>}
    {next && <button type="button" disabled={busy || !online} onClick={() => void load(next)}>加载更多目录项</button>}
    {!path && <button type="button" disabled={busy || !online} onClick={() => setRevision(value => value + 1)}>刷新目录</button>}
  </>;
}

export function WorkspaceFiles({ workspace, online, addEntry, loadDraft }: {
  workspace: string; online: boolean; addEntry: (path: string) => void; loadDraft: (file: WorkspaceFileContent) => void;
}) {
  const [selected, setSelected] = useState("");
  const [file, setFile] = useState<WorkspaceFileContent>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const scope = useRef(0);
  useEffect(() => { scope.current++; setSelected(""); setFile(undefined); setError(""); setBusy(false); return () => { scope.current++; }; }, [workspace, online]);
  async function select(path: string) {
    const visit = ++scope.current;
    setSelected(path); setFile(undefined); setError(""); setBusy(true);
    try {
      const value = await call("workspace.fileRead", workspace, {path});
      if (visit === scope.current) setFile(value);
    } catch (cause) { if (visit === scope.current) setError(cause instanceof Error ? cause.message : "文件读取失败"); }
    finally { if (visit === scope.current) setBusy(false); }
  }
  return <section aria-label="测试目录" className="workspace-files">
    <div><h3>测试目录</h3><Directory key={workspace} workspace={workspace} path="" online={online} selected={selected} select={path => void select(path)} /></div>
    <div className="file-preview">{busy && <p role="status">正在读取 {selected}…</p>}{error && <p role="alert">{error}</p>}
      {file && <><h3>{file.path}</h3><p className="muted">SHA-256 <code>{file.hash}</code> · 已读快照</p>
        <pre data-testid="workspace-file-source">{file.source}</pre>
        {/\.(?:ts|tsx|mts|cts)$/.test(file.path) && <div className="actions">
          <button disabled={!online} onClick={() => addEntry(file.path)}>加入收集入口</button>
          <button disabled={!online} onClick={() => loadDraft(file)}>以此源码替换编辑器，另存新草稿</button>
        </div>}
        <p className="muted">读取与编辑草稿不覆盖项目文件。冻结项目收集会重新读取实际文件并保存完整模块图。</p>
      </>}
      {!file && !busy && !error && <p className="muted">从所选测试工作区读取 TypeScript、JSON 与锁文件。选择文件查看源码和内容哈希。</p>}
    </div>
  </section>;
}
