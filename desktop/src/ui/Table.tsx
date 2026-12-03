import type { Key, ReactNode } from "react";

export interface TableColumn<T> {
  key: string;
  label: ReactNode;
  width?: number | string;
  render?: (row: T, index: number) => ReactNode;
}

export interface TableProps<T> {
  columns: Array<TableColumn<T>>;
  rows: T[];
  onRowClick?: (row: T, index: number) => void;
  empty?: ReactNode;
}

export function Table<T>({ columns, rows, onRowClick, empty = "暂无数据" }: TableProps<T>) {
  function rowKey(row: T, index: number): Key {
    const candidate = row as Record<string, unknown>;
    const value = candidate.id ?? candidate.runId ?? candidate.deviceId ?? candidate.caseId;
    return typeof value === "string" || typeof value === "number" ? value : index;
  }

  function cell(row: T, column: TableColumn<T>, index: number) {
    if (column.render) return column.render(row, index);
    const value = (row as Record<string, unknown>)[column.key];
    if (value === null || value === undefined || value === "") return "—";
    if (typeof value === "string" || typeof value === "number") return value;
    return String(value);
  }

  return (
    <div className="ui-table-scroll">
      <table className="ui-table">
        <thead>
          <tr>
            {columns.map(column => (
              <th key={column.key} scope="col" style={{ width: column.width }}>
                {column.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.length ? rows.map((row, index) => (
            <tr
              key={rowKey(row, index)}
              className={onRowClick ? "is-clickable" : undefined}
              tabIndex={onRowClick ? 0 : undefined}
              onClick={onRowClick ? () => onRowClick(row, index) : undefined}
              onKeyDown={onRowClick ? event => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  onRowClick(row, index);
                }
              } : undefined}
            >
              {columns.map(column => <td key={column.key}>{cell(row, column, index)}</td>)}
            </tr>
          )) : (
            <tr>
              <td className="ui-table-empty" colSpan={columns.length}>{empty}</td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}
