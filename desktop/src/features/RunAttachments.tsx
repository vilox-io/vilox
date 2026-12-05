import { useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Search } from "lucide-react";
import type { RunAttachment, RunCell } from "../run-submission";
import { cellDirectory } from "../run-submission";
import { Dialog, Input, Skeleton } from "../ui";
import { useEngineFile } from "./RunTrace";

function formatSize(bytes?: number) {
  if (bytes === undefined) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function attachmentPath(runId: string, cell: RunCell, name: string) {
  return cellDirectory(runId, cell).replace(/\/+$/, "") + "/attachments/" + name;
}

function isImage(attachment: RunAttachment) {
  return (attachment.contentType ?? "").startsWith("image/");
}

function isJson(attachment: RunAttachment) {
  const type = attachment.contentType ?? "";
  return type.includes("json") || attachment.name.endsWith(".json");
}

function ImageAttachment({
  workspace,
  path,
  name,
}: {
  workspace: string;
  path: string;
  name: string;
}) {
  const file = useEngineFile(workspace, path, "blob");
  const [open, setOpen] = useState(false);
  if (file.loading) return <Skeleton lines={3} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (!file.url) return <Skeleton lines={3} />;
  return (
    <>
      <button type="button" className="s4-attachment-thumb" onClick={() => setOpen(true)}>
        <img src={file.url} alt={name} />
      </button>
      <Dialog open={open} onClose={() => setOpen(false)} title={name}>
        <img className="s4-attachment-full" src={file.url} alt={name} />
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
  if (value === null) return "null".includes(query);
  if (typeof value === "string") return value.toLowerCase().includes(query);
  if (typeof value === "number" || typeof value === "boolean") return String(value).includes(query);
  if (Array.isArray(value)) return value.some(item => jsonMatches(item, query));
  if (typeof value === "object") {
    return Object.entries(value as Record<string, unknown>).some(
      ([key, item]) => key.toLowerCase().includes(query) || jsonMatches(item, query),
    );
  }
  return false;
}

function JsonTreeNode({ label, value, query, depth }: JsonTreeNodeProps) {
  const [open, setOpen] = useState(depth < 2);
  const expandable = value !== null && typeof value === "object";
  if (!expandable) {
    if (query && !label.toLowerCase().includes(query) && !jsonMatches(value, query)) return null;
    return (
      <div className="s4-json-leaf" style={{ paddingLeft: depth * 14 }}>
        <span className="s4-json-key">{label}</span>
        <span className="s4-json-value">{value === null ? "null" : typeof value === "string" ? JSON.stringify(value) : String(value)}</span>
      </div>
    );
  }
  const entries = Array.isArray(value)
    ? value.map((item, index) => [String(index), item] as const)
    : Object.entries(value as Record<string, unknown>);
  const visible = entries.filter(([key, item]) =>
    !query || key.toLowerCase().includes(query) || jsonMatches(item, query),
  );
  if (query && !visible.length && !label.toLowerCase().includes(query)) return null;
  return (
    <div className="s4-json-node">
      <button
        type="button"
        className="s4-json-toggle"
        style={{ paddingLeft: depth * 14 }}
        onClick={() => setOpen(current => !current)}
      >
        {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        <span className="s4-json-key">{label}</span>
        <span className="s4-json-meta">{Array.isArray(value) ? `[${entries.length}]` : `{${entries.length}}`}</span>
      </button>
      {open && visible.map(([key, item]) => (
        <JsonTreeNode key={key} label={key} value={item} query={query} depth={depth + 1} />
      ))}
    </div>
  );
}

function JsonAttachment({
  workspace,
  path,
}: {
  workspace: string;
  path: string;
}) {
  const file = useEngineFile(workspace, path, "text");
  const [query, setQuery] = useState("");
  const parsed = useMemo(() => {
    try {
      return { ok: true as const, value: JSON.parse(file.text) as unknown };
    } catch {
      return { ok: false as const, value: null };
    }
  }, [file.text]);
  if (file.loading) return <Skeleton lines={5} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  if (!parsed.ok) {
    return <pre className="s4-code-block s4-attachment-text">{file.text}</pre>;
  }
  const needle = query.trim().toLowerCase();
  return (
    <div className="s4-json-attachment">
      <Input
        size="sm"
        icon={<Search size={14} strokeWidth={1.75} />}
        placeholder="搜索键或值"
        value={query}
        onChange={event => setQuery(event.target.value)}
      />
      <div className="s4-json-tree">
        <JsonTreeNode label="root" value={parsed.value} query={needle} depth={0} />
      </div>
    </div>
  );
}

function TextAttachment({
  workspace,
  path,
}: {
  workspace: string;
  path: string;
}) {
  const file = useEngineFile(workspace, path, "text");
  if (file.loading) return <Skeleton lines={4} />;
  if (file.error) return <p className="s4-inline-error" role="alert">{file.error}</p>;
  return <pre className="s4-code-block s4-attachment-text">{file.text}</pre>;
}

function AttachmentBody({
  workspace,
  runId,
  cell,
  attachment,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  attachment: RunAttachment;
}) {
  const path = attachmentPath(runId, cell, attachment.name);
  if (isImage(attachment)) return <ImageAttachment workspace={workspace} path={path} name={attachment.name} />;
  if (isJson(attachment)) return <JsonAttachment workspace={workspace} path={path} />;
  return <TextAttachment workspace={workspace} path={path} />;
}

export function RunAttachments({
  workspace,
  runId,
  cell,
  attachments,
  defaultOpen,
}: {
  workspace: string;
  runId: string;
  cell: RunCell;
  attachments: RunAttachment[];
  defaultOpen?: boolean;
}) {
  const [open, setOpen] = useState(defaultOpen ?? attachments.length <= 3);
  if (!attachments.length) return null;
  return (
    <div className="s4-attachments">
      <button type="button" className="s4-attachments-head" onClick={() => setOpen(current => !current)}>
        {open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
        <strong>附件</strong>
        <span className="s4-attachments-count">{attachments.length}</span>
      </button>
      {open && (
        <div className="s4-attachments-body">
          {attachments.map(attachment => (
            <section key={attachment.name} className="s4-attachment">
              <header className="s4-attachment-head">
                <strong>{attachment.name}</strong>
                <span className="s4-attachment-meta">
                  {(attachment.step ?? 0) > 0 && <>步骤 {attachment.step} · </>}
                  {attachment.contentType ?? "file"}
                  {attachment.size !== undefined && <> · {formatSize(attachment.size)}</>}
                </span>
              </header>
              <AttachmentBody workspace={workspace} runId={runId} cell={cell} attachment={attachment} />
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
