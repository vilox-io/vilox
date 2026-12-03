import { CodeEditor } from "../ui/CodeEditor";

export function BodyPane({
  title,
  body,
  readOnly = true,
  hint,
  onPointer,
}: {
  title: string;
  body: string;
  readOnly?: boolean;
  hint?: string;
  onPointer?: (pointer: string, value: unknown) => void;
}) {
  return <section className="mock-body-pane">
    <header>
      <strong>{title}</strong>
      {hint && <span>{hint}</span>}
    </header>
    <CodeEditor value={body} readOnly={readOnly} ariaLabel={title} minHeight={220} onPointer={onPointer} />
  </section>;
}

export function HeaderTable({
  title,
  headers,
  open = false,
}: {
  title: string;
  headers?: Record<string, string>;
  open?: boolean;
}) {
  const entries = Object.entries(headers ?? {});
  return <details className="mock-headers-block" open={open}>
    <summary>{title}<span>{entries.length}</span></summary>
    {entries.length
      ? <table><tbody>{entries.map(([name, value]) => <tr key={name}><th>{name}</th><td>{value}</td></tr>)}</tbody></table>
      : <p className="mock-empty-note">没有已保存的{title}</p>}
  </details>;
}
