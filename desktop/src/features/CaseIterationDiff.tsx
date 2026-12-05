type DiffKind = "same" | "add" | "remove";

interface DiffLine {
  kind: DiffKind;
  text: string;
  current?: number;
  previous?: number;
}

function lines(source: string) {
  return source.replace(/\r\n/g, "\n").split("\n");
}

function diffLines(previous: string, current: string): DiffLine[] {
  const before = lines(previous);
  const after = lines(current);
  const rows = before.length + 1;
  const columns = after.length + 1;
  if (before.length > 1200 || after.length > 1200) {
    return [
      ...before.map((text, index) => ({ kind: "remove" as const, text, previous: index + 1 })),
      ...after.map((text, index) => ({ kind: "add" as const, text, current: index + 1 })),
    ];
  }
  const table = Array.from({ length: rows }, () => new Uint32Array(columns));
  for (let i = before.length - 1; i >= 0; i--) {
    for (let j = after.length - 1; j >= 0; j--) {
      table[i][j] = before[i] === after[j]
        ? table[i + 1][j + 1] + 1
        : Math.max(table[i + 1][j], table[i][j + 1]);
    }
  }
  const result: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < before.length && j < after.length) {
    if (before[i] === after[j]) {
      result.push({ kind: "same", text: before[i], previous: i + 1, current: j + 1 });
      i++;
      j++;
    } else if (table[i + 1][j] >= table[i][j + 1]) {
      result.push({ kind: "remove", text: before[i], previous: i + 1 });
      i++;
    } else {
      result.push({ kind: "add", text: after[j], current: j + 1 });
      j++;
    }
  }
  while (i < before.length) { result.push({ kind: "remove", text: before[i], previous: i + 1 }); i++; }
  while (j < after.length) { result.push({ kind: "add", text: after[j], current: j + 1 }); j++; }
  return result;
}

export function CaseVersionDiff({
  current,
  previous,
  previousLabel = "历史",
  currentLabel = "当前",
}: {
  current: string;
  previous: string;
  previousLabel?: string;
  currentLabel?: string;
}) {
  const rows = diffLines(previous, current);
  const added = rows.filter(row => row.kind === "add").length;
  const removed = rows.filter(row => row.kind === "remove").length;
  return (
    <div className="case-diff">
      <div className="case-diff-summary">
        <span>{previousLabel} → {currentLabel}</span>
        <span><span className="case-diff-added">+{added}</span> <span className="case-diff-removed">−{removed}</span></span>
      </div>
      {added === 0 && removed === 0 ? (
        <p className="case-muted-line">两个版本内容相同。</p>
      ) : (
        <div className="case-diff-lines" role="table" aria-label="用例版本差异">
          {rows.map((row, index) => (
            <div className={"case-diff-line is-" + row.kind} role="row" key={index}>
              <span className="case-diff-number" role="cell">{row.previous ?? ""}</span>
              <span className="case-diff-number" role="cell">{row.current ?? ""}</span>
              <span className="case-diff-mark" role="cell">{row.kind === "add" ? "+" : row.kind === "remove" ? "−" : " "}</span>
              <code role="cell">{row.text || " "}</code>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
