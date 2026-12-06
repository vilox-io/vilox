import { useState } from "react";
import { CodeEditor } from "../ui/CodeEditor";
import { SegmentedControl } from "../ui";

function formattedJSON(value: string) {
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
}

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
  const [mode, setMode] = useState<"formatted" | "raw">("formatted");
  const formatted = formattedJSON(body);
  const canFormat = formatted !== body;
  const value = mode === "formatted" ? formatted : body;
  return <section className="mock-body-pane">
    <header>
      <strong>{title}</strong>
      {hint && <span>{hint}</span>}
      {canFormat && (
        <SegmentedControl
          ariaLabel={`${title}显示方式`}
          items={[
            { id: "formatted", label: "格式化" },
            { id: "raw", label: "原文" },
          ]}
          value={mode}
          onChange={(id) => setMode(id as "formatted" | "raw")}
        />
      )}
    </header>
    <CodeEditor value={value} readOnly={readOnly} ariaLabel={title} minHeight={220} onPointer={onPointer} />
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
