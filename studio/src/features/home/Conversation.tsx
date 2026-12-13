import {
  ArrowUpRight,
  Camera,
  CheckCircle2,
  CircleX,
  FileBox,
  ListTree,
  LoaderCircle,
  Play,
  RadioTower,
  ScrollText,
  ShieldQuestion,
  Sparkles,
  Wrench,
} from "lucide-react";
import { Badge, Button } from "../../ui";
import type {
  HomeConfirmEntry,
  HomeConversationEntry,
  HomeEvidenceKind,
  HomeEvidenceRef,
  HomeReportEntry,
  HomeTextEntry,
  HomeToolEntry,
} from "./session";

const TOOL_STATUS = {
  running: { tone: "info" as const, label: "执行中" },
  ok: { tone: "ok" as const, label: "完成" },
  error: { tone: "err" as const, label: "失败" },
};

const EVIDENCE_ICON: Record<HomeEvidenceKind, typeof Camera> = {
  screenshot: Camera,
  tree: ListTree,
  log: ScrollText,
  network: RadioTower,
  run: Play,
  file: FileBox,
};

const RISK = {
  low: { tone: "muted" as const, label: "低风险" },
  medium: { tone: "warn" as const, label: "会改动工作区或设备" },
  high: { tone: "err" as const, label: "高风险操作" },
};

function duration(value?: number) {
  if (value === undefined) return "";
  if (value < 1000) return value + " ms";
  return (value / 1000).toFixed(value < 10_000 ? 1 : 0) + " s";
}

function TextEntry({ entry }: { entry: HomeTextEntry }) {
  if (entry.role === "user") {
    return (
      <div className="home-message home-message--user">
        <div className="home-user-bubble">{entry.text}</div>
      </div>
    );
  }
  return (
    <div className="home-message home-message--assistant">
      <span className="home-assistant-mark" aria-hidden="true">
        <Sparkles size={15} strokeWidth={1.75} />
      </span>
      <div className="home-assistant-copy">{entry.text}</div>
    </div>
  );
}

function ToolEntry({ entry, onOpenRun }: { entry: HomeToolEntry; onOpenRun: (runId: string) => void }) {
  const status = TOOL_STATUS[entry.status];
  return (
    <article className={"home-tool home-tool--" + entry.status}>
      <span className="home-tool-mark" aria-hidden="true">
        {entry.status === "running"
          ? <LoaderCircle className="home-tool-spinner" size={15} strokeWidth={1.75} />
          : <Wrench size={15} strokeWidth={1.75} />}
      </span>
      <div className="home-tool-copy">
        <div className="home-tool-line">
          <code>{entry.method}</code>
          <Badge tone={status.tone}>{status.label}</Badge>
          {entry.durationMs !== undefined && <span className="home-tool-duration">{duration(entry.durationMs)}</span>}
        </div>
        <span className="home-tool-title">{entry.title}</span>
        {entry.summary && <p className="home-tool-summary">{entry.summary}</p>}
        {entry.evidence && entry.evidence.length > 0 && (
          <EvidenceItems items={entry.evidence} onOpenRun={onOpenRun} />
        )}
        {entry.detail && (
          <details className="home-tool-detail">
            <summary>错误详情</summary>
            <pre>{entry.detail}</pre>
          </details>
        )}
        {entry.params && (
          <details className="home-tool-detail">
            <summary>调用参数</summary>
            <pre>{entry.params}</pre>
          </details>
        )}
        {entry.result && (
          <details className="home-tool-detail">
            <summary>运行结果</summary>
            <pre>{entry.result}</pre>
          </details>
        )}
      </div>
    </article>
  );
}

function EvidenceItems({ items, onOpenRun }: { items: HomeEvidenceRef[]; onOpenRun: (runId: string) => void }) {
  return (
    <div className="home-evidence-items">
      {items.map((item, index) => {
        const Icon = EVIDENCE_ICON[item.kind];
        const body = (
          <>
            <span className="home-evidence-icon" aria-hidden="true"><Icon size={14} strokeWidth={1.75} /></span>
            <span className="home-evidence-copy">
              <strong>{item.label}</strong>
              {item.ref && <code title={item.ref}>{item.ref}</code>}
            </span>
          </>
        );
        return item.runId
          ? (
            <button
              type="button"
              className="home-evidence-item"
              key={item.kind + index}
              onClick={() => onOpenRun(item.runId!)}
            >
              {body}
            </button>
          )
          : <span className="home-evidence-item" key={item.kind + index}>{body}</span>;
      })}
    </div>
  );
}

function ReportEntry({ entry, onOpenRun }: { entry: HomeReportEntry; onOpenRun: (runId: string) => void }) {
  const runIds = entry.items.flatMap(item => item.runId ? [item.runId] : []);
  const evidence = entry.items.filter(item => !item.runId);
  return (
    <article className="home-ai-report">
      <header className="home-ai-report-head">
        <span>验证报告</span>
        {runIds.length > 0 && (
          <div className="home-ai-report-actions">
            {runIds.map(runId => (
              <button
                key={runId}
                type="button"
                className="home-ai-link home-ai-link--primary"
                onClick={() => onOpenRun(runId)}
                title={runId}
              >
                打开运行详情 {runIds.length > 1 && runId.slice(-6)}
                <ArrowUpRight size={12} strokeWidth={1.75} aria-hidden="true" />
              </button>
            ))}
          </div>
        )}
      </header>
      {entry.summary && <div className="home-ai-report-body"><p>{entry.summary}</p></div>}
      {evidence.length > 0 && <EvidenceItems items={evidence} onOpenRun={onOpenRun} />}
    </article>
  );
}

function ConfirmEntry({
  entry,
  disabled,
  onChoose,
}: {
  entry: HomeConfirmEntry;
  disabled: boolean;
  onChoose: (entryId: string, optionId: string) => void;
}) {
  const resolved = entry.options.find(option => option.id === entry.resolvedOptionId);
  const risk = entry.risk ? RISK[entry.risk] : undefined;
  return (
    <article className="home-confirm">
      <div className="home-confirm-head">
        <span className="home-confirm-mark" aria-hidden="true">
          <ShieldQuestion size={16} strokeWidth={1.75} />
        </span>
        <div className="home-confirm-copy">
          <strong>{entry.options.length ? "需要你确认" : "等待你的回复"}</strong>
          <p>{entry.question}</p>
          {entry.detail && <span className="home-confirm-detail">{entry.detail}</span>}
        </div>
      </div>
      {risk && <Badge tone={risk.tone}>{risk.label}</Badge>}
      {resolved ? (
        <p className="home-confirm-resolved">
          <CheckCircle2 size={14} strokeWidth={1.75} aria-hidden="true" />
          已选择：{resolved.label}
        </p>
      ) : (
        <div className="home-confirm-actions">
          {entry.options.map(option => (
            <Button
              key={option.id}
              size="sm"
              variant={option.tone === "danger" ? "danger" : option.tone === "primary" ? "primary" : "secondary"}
              disabled={disabled}
              onClick={() => onChoose(entry.id, option.id)}
            >
              {option.label}
            </Button>
          ))}
        </div>
      )}
    </article>
  );
}

export function ConversationEntry({
  entry,
  confirming,
  onConfirm,
  onOpenRun,
}: {
  entry: HomeConversationEntry;
  confirming: boolean;
  onConfirm: (entryId: string, optionId: string) => void;
  onOpenRun: (runId: string) => void;
}) {
  if (entry.kind === "text") return <TextEntry entry={entry} />;
  if (entry.kind === "tool") return <ToolEntry entry={entry} onOpenRun={onOpenRun} />;
  if (entry.kind === "report") return <ReportEntry entry={entry} onOpenRun={onOpenRun} />;
  return <ConfirmEntry entry={entry} disabled={confirming} onChoose={onConfirm} />;
}

export function ConversationError({ message }: { message: string }) {
  return (
    <p className="home-conversation-error" role="alert">
      <CircleX size={14} strokeWidth={1.75} aria-hidden="true" />
      {message}
    </p>
  );
}
