import { useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Download, Search } from "lucide-react";
import type { RunAttachment, RunCell } from "../run-submission";
import { cellDirectory } from "../run-submission";
import { Button, Dialog, Input, Skeleton } from "../ui";
import { downloadEngineFile } from "../report-download";
import { useEngineFile } from "./RunTrace";

function formatSize(bytes?: number) {
  if (bytes === undefined) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

const RASTER_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/gif",
  "image/webp",
]);

function ImageAttachment({
  workspace,
  path,
  name,
  mimeType,
}: {
  workspace: string;
  path: string;
  name: string;
  mimeType: string;
}) {
  const file = useEngineFile(workspace, path, "blob", mimeType);
  const [view, setView] = useState<"fit" | "actual" | null>(null);
  const [invalid, setInvalid] = useState(false);
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (!file.url) return <Skeleton lines={3} />;
  if (invalid) {
    return (
      <>
        <p className="s4-inline-error" role="alert">无法解码图片</p>
        <DownloadAttachment workspace={workspace} path={path} name={name} />
      </>
    );
  }
  return (
    <>
      <button
        type="button"
        className="s4-attachment-thumb"
        aria-label={`查看原图：${name}`}
        aria-haspopup="dialog"
        onClick={() => setView("fit")}
      >
        <img src={file.url} alt={name} onError={() => setInvalid(true)} />
      </button>
      <Dialog
        open={view !== null}
        onClose={() => setView(null)}
        title={name}
        footer={
          <Button size="sm" onClick={() => setView(view === "fit" ? "actual" : "fit")}>
            {view === "fit" ? "原始尺寸" : "适应窗口"}
          </Button>
        }
      >
        <div
          className={"s4-attachment-viewer" + (view === "actual" ? " is-actual" : "")}
          role="region"
          aria-label={`原图：${name}`}
          tabIndex={0}
        >
          <img className="s4-attachment-full" src={file.url} alt={name} />
        </div>
      </Dialog>
    </>
  );
}

type JsonTreeNodeProps = {
  label: string;
  value: unknown;
  query: string;
  depth: number;
};

function jsonMatches(value: unknown, query: string): boolean {
  if (!query) return true;
  if (value === null || typeof value !== "object") return String(value).toLowerCase().includes(query);
  return Object.entries(value).some(
    ([key, item]) => key.toLowerCase().includes(query) || jsonMatches(item, query),
  );
}

function JsonTreeNode({ label, value, query, depth }: JsonTreeNodeProps) {
  const [open, setOpen] = useState(depth < 2 || Boolean(query));
  const indent = { paddingInlineStart: `min(${depth * 14}px, 30%)` };
  if (value === null || typeof value !== "object") {
    return (
      <div className="s4-json-leaf" style={indent}>
        <span className="s4-json-key">{label}</span>
        <span className="s4-json-value">{JSON.stringify(value)}</span>
      </div>
    );
  }
  const entries = Object.entries(value);
  return (
    <div className="s4-json-node">
      <button
        type="button"
        className="s4-json-toggle"
        aria-expanded={open}
        style={indent}
        onClick={() => setOpen(current => !current)}
      >
        {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        <span className="s4-json-key">{label}</span>
        <span className="s4-json-meta">{Array.isArray(value) ? `[${entries.length}]` : `{${entries.length}}`}</span>
      </button>
      {open && entries.map(([key, item]) => {
        const childQuery = key.toLowerCase().includes(query) ? "" : query;
        if (!jsonMatches(item, childQuery)) return null;
        return <JsonTreeNode key={key} label={key} value={item} query={childQuery} depth={depth + 1} />;
      })}
    </div>
  );
}

function JsonAttachment({ text }: { text: string }) {
  const [query, setQuery] = useState("");
  const parsed = useMemo(() => {
    try {
      return JSON.parse(text) as unknown;
    } catch {
      return undefined;
    }
  }, [text]);
  if (parsed === undefined) {
    return <pre className="s4-code-block s4-attachment-text" tabIndex={0}>{text}</pre>;
  }
  const needle = query.trim().toLowerCase();
  return (
    <div className="s4-json-attachment">
      <Input
        size="sm"
        icon={<Search size={14} strokeWidth={1.75} />}
        aria-label="搜索 JSON 键或值"
        placeholder="搜索键或值"
        value={query}
        onChange={event => setQuery(event.target.value)}
      />
      <div className="s4-json-tree" tabIndex={0} role="region" aria-label="JSON 内容">
        {jsonMatches(parsed, needle)
          ? <JsonTreeNode key={needle} label="root" value={parsed} query={needle} depth={0} />
          : <span role="status">没有匹配的键或值</span>}
      </div>
    </div>
  );
}

function TextAttachment({
  workspace,
  path,
  json,
}: {
  workspace: string;
  path: string;
  json: boolean;
}) {
  const file = useEngineFile(workspace, path, "text");
  if (file.loading) return <Skeleton lines={4} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (json) return <JsonAttachment text={file.text} />;
  return <pre className="s4-code-block s4-attachment-text" tabIndex={0}>{file.text}</pre>;
}

function DownloadAttachment({
  workspace,
  path,
  name,
}: {
  workspace: string;
  path: string;
  name: string;
}) {
  const [downloading, setDownloading] = useState(false);
  const [error, setError] = useState("");
  async function handleDownload() {
    setDownloading(true);
    setError("");
    try {
      await downloadEngineFile(workspace, path, name);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "下载失败");
    } finally {
      setDownloading(false);
    }
  }
  return (
    <>
      <button
        type="button"
        className="s4-attachment-download"
        aria-label={`下载附件：${name}`}
        aria-busy={downloading || undefined}
        disabled={downloading}
        onClick={() => void handleDownload()}
      >
        <Download size={14} strokeWidth={1.75} />
        {downloading ? "正在下载" : "下载附件"}
      </button>
      {error && <p className="s4-inline-error" role="alert">{error}</p>}
    </>
  );
}

function Attachment({
  workspace,
  directory,
  attachment,
  initiallyOpen,
}: {
  workspace: string;
  directory: string;
  attachment: RunAttachment;
  initiallyOpen: boolean;
}) {
  const [open, setOpen] = useState(initiallyOpen);
  const { name, step, size } = attachment;
  const path = `${directory}/attachments/${name}`;
  const type = (attachment.contentType ?? "").split(";", 1)[0].trim().toLowerCase();
  const image = RASTER_TYPES.has(type);
  const json = type === "application/json" || type.endsWith("+json");
  const info = (
    <span className="s4-attachment-info">
      <strong>{name}</strong>
      <span className="s4-attachment-meta">
        {step > 0 && <>步骤 {step} · </>}
        {!type || type === "application/octet-stream" ? "二进制文件" : type}
        {size !== undefined && <> · {formatSize(size)}</>}
      </span>
    </span>
  );
  if (!image && !json && type !== "text/plain") {
    return (
      <section className="s4-attachment">
        <header className="s4-attachment-head">{info}</header>
        <DownloadAttachment workspace={workspace} path={path} name={name} />
      </section>
    );
  }
  return (
    <section className="s4-attachment">
      <button type="button" className="s4-attachment-head" aria-expanded={open} onClick={() => setOpen(!open)}>
        {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
        {info}
      </button>
      {open && (image
        ? <ImageAttachment workspace={workspace} path={path} name={name} mimeType={type} />
        : <TextAttachment workspace={workspace} path={path} json={json} />)}
    </section>
  );
}

export function RunAttachments({
  workspace,
  runId,
  cell,
  attachments,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  attachments: RunAttachment[];
}) {
  if (!attachments.length) return null;
  const directory = cellDirectory(runId, cell);
  return (
    <AttachmentList
      key={`${workspace}\n${directory}`}
      workspace={workspace}
      directory={directory}
      attachments={attachments}
    />
  );
}

function AttachmentList({ workspace, directory, attachments }: {
  workspace: string;
  directory: string;
  attachments: RunAttachment[];
}) {
  const initiallyOpen = attachments.length <= 3;
  const [open, setOpen] = useState(initiallyOpen);
  return (
    <div className="s4-attachments">
      <button
        type="button"
        className="s4-attachments-head"
        aria-expanded={open}
        onClick={() => setOpen(current => !current)}
      >
        {open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
        <strong>附件（{attachments.length}）</strong>
      </button>
      {open && (
        <div className="s4-attachments-body">
          {attachments.map(attachment => (
            <Attachment
              key={attachment.name}
              workspace={workspace}
              directory={directory}
              attachment={attachment}
              initiallyOpen={initiallyOpen}
            />
          ))}
        </div>
      )}
    </div>
  );
}
