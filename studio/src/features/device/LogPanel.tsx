import { memo, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Pause, Play, Search, Trash2 } from "lucide-react";
import { openDeviceLogs } from "./contracts";
import { Badge, Button, EmptyState, StatusDot } from "../../ui";

type DeviceLogRow = {
  line: number;
  ts: string;
  level: string;
  tag: string;
  message: string;
};

const levelRank: Record<string, number> = {
  verbose: 0,
  debug: 1,
  info: 2,
  warn: 3,
  warning: 3,
  error: 4,
  fatal: 5,
};
const levelFilters = [
  { id: "all", label: "全部" },
  { id: "info", label: "Info" },
  { id: "warn", label: "Warn" },
  { id: "error", label: "Error" },
] as const;

function levelTone(level: string) {
  const value = level.toLowerCase();
  if (value === "error" || value === "fatal") return "err" as const;
  if (value === "warn" || value === "warning") return "warn" as const;
  if (value === "debug" || value === "verbose") return "muted" as const;
  return "info" as const;
}

function clock(value: string) {
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return value;
  return date.toLocaleTimeString("zh-CN", { hour12: false });
}

function readRow(value: unknown, line: number): DeviceLogRow | null {
  if (!value || typeof value !== "object") return null;
  const row = value as Record<string, unknown>;
  if (typeof row.ts !== "string" || typeof row.level !== "string" ||
      typeof row.tag !== "string" || typeof row.message !== "string") return null;
  return { line, ts: row.ts, level: row.level, tag: row.tag, message: row.message };
}

const LogRow = memo(function LogRow({ row }: { row: DeviceLogRow }) {
  return (
    <div className="console-log-row">
      <time>{clock(row.ts)}</time>
      <Badge tone={levelTone(row.level)}>{row.level}</Badge>
      <code>{row.tag}</code>
      <span>{row.message}</span>
    </div>
  );
});

export function LogPanel({
  workspace,
  deviceId,
  active,
}: {
  workspace: string;
  deviceId: string;
  active: boolean;
}) {
  const [rows, setRows] = useState<DeviceLogRow[]>([]);
  const [level, setLevel] = useState<(typeof levelFilters)[number]["id"]>("all");
  const [query, setQuery] = useState("");
  const [paused, setPaused] = useState(false);
  const [status, setStatus] = useState("尚未连接");
  const [tone, setTone] = useState<"ok" | "info" | "err">("info");
  const scroller = useRef<HTMLDivElement>(null);
  const followTail = useRef(true);
  const pending = useRef<DeviceLogRow[]>([]);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;

  useEffect(() => {
    setRows([]);
    followTail.current = true;
    pending.current = [];
    setPaused(false);
    if (!active) {
      setStatus("未打开");
      setTone("info");
      return;
    }
    let disposed = false;
    let nextLine = 0;
    let frame: number | undefined;
    let stream: EventSource | undefined;
    setStatus("正在连接日志...");
    setTone("info");
    void openDeviceLogs(workspace, deviceId).then(ticket => {
      if (disposed) return;
      stream = new EventSource(ticket.url);
      stream.onopen = () => {
        if (disposed) return;
        setStatus("实时日志");
        setTone("ok");
      };
      stream.onmessage = event => {
        if (disposed || typeof event.data !== "string") return;
        let row: DeviceLogRow | null = null;
        try { row = readRow(JSON.parse(event.data), nextLine++); }
        catch { return; }
        if (!row) return;
        pending.current.push(row);
        if (pending.current.length > 4000) pending.current.shift();
        if (pausedRef.current || frame !== undefined) return;
        frame = requestAnimationFrame(() => {
          frame = undefined;
          if (!pausedRef.current) setRows(pending.current.slice());
        });
      };
      stream.onerror = () => {
        if (disposed) return;
        setStatus("日志流已断开");
        setTone("err");
        stream?.close();
      };
    }).catch(reason => {
      if (disposed) return;
      setStatus(reason instanceof Error ? reason.message : "日志流不可用");
      setTone("err");
    });
    return () => {
      disposed = true;
      if (frame !== undefined) cancelAnimationFrame(frame);
      stream?.close();
    };
  }, [active, deviceId, workspace]);

  useEffect(() => {
    if (!paused) setRows(pending.current.slice());
  }, [paused]);

  // Evicting the first row can shift the browser's scroll anchor. Pin the
  // tail before that adjustment is reported as a user scroll away from it.
  useLayoutEffect(() => {
    if (paused || !followTail.current) return;
    const element = scroller.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [rows, paused, level, query]);

  const minimum = level === "all" ? 0 : levelRank[level];
  const needle = query.trim().toLowerCase();
  const visible = rows.filter(row => {
    if (level !== "all" && (levelRank[row.level.toLowerCase()] ?? 0) < minimum) return false;
    if (!needle) return true;
    return `${row.tag}\n${row.message}\n${row.level}`.toLowerCase().includes(needle);
  });

  return (
    <section className="console-log-panel" aria-label="设备日志">
      <div className="console-panel-toolbar">
        <div className="console-panel-title">
          <StatusDot tone={tone} label={status} />
          <Badge tone="muted">{visible.length}</Badge>
        </div>
        <div className="console-toolbar-actions">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            icon={paused ? <Play size={15} strokeWidth={1.75} /> : <Pause size={15} strokeWidth={1.75} />}
            aria-label={paused ? "继续日志" : "暂停日志"}
            title={paused ? "继续" : "暂停"}
            onClick={() => setPaused(value => !value)}
          >
            {paused ? "继续" : "暂停"}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            icon={<Trash2 size={15} strokeWidth={1.75} />}
            aria-label="清空日志"
            title="清空"
            onClick={() => {
              pending.current = [];
              followTail.current = true;
              setRows([]);
            }}
          />
        </div>
      </div>
      <div className="console-log-tools">
        <label className="console-search">
          <Search size={14} strokeWidth={1.75} aria-hidden="true" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder="筛选标签或内容"
            aria-label="筛选日志"
          />
        </label>
        <div className="console-levels" role="group" aria-label="日志级别">
          {levelFilters.map(item => (
            <button
              key={item.id}
              type="button"
              className={level === item.id ? "is-selected" : ""}
              onClick={() => setLevel(item.id)}
            >
              {item.label}
            </button>
          ))}
        </div>
      </div>
      <div
        ref={scroller}
        className="console-log-rows"
        aria-live={paused ? "off" : "polite"}
        onScroll={({ currentTarget }) => {
          followTail.current = currentTarget.scrollHeight - currentTarget.clientHeight - currentTarget.scrollTop <= 2;
        }}
      >
        {!visible.length ? (
          <EmptyState
            title={rows.length ? "没有匹配的日志" : status === "实时日志" ? "等待设备日志" : "日志尚未连接"}
            description={rows.length ? "调整级别或关键词。" : "打开日志面板后,当前设备的输出会实时出现在这里。"}
          />
        ) : visible.map(row => <LogRow key={row.line} row={row} />)}
      </div>
      {paused && <p className="console-panel-note">已暂停显示;后台新日志会在继续后补上。</p>}
    </section>
  );
}
