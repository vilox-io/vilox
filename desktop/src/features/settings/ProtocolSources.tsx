import { useEffect, useState } from "react";
import { GitBranch, RefreshCw } from "lucide-react";
import { Badge, Button, Skeleton, toast } from "../../ui";
import {
  listProtocolSources,
  updateProtocolSource,
  type ProtocolSource,
  type ProtocolSourceState,
} from "./rpc";

const stateView: Record<ProtocolSourceState, { label: string; tone: "ok" | "warn" | "err" | "info" | "muted" }> = {
  missing: { label: "未编译", tone: "muted" },
  ready: { label: "已就绪", tone: "ok" },
  updating: { label: "更新中", tone: "info" },
  failed: { label: "失败", tone: "err" },
};

function compiledLabel(value: string) {
  if (!value) return "尚未编译";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return value;
  return parsed.toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function errorLabel(error: { file?: string; line?: number; message: string }) {
  const location = [error.file, error.line ? String(error.line) : ""].filter(Boolean).join(":");
  return (location ? location + " " : "") + error.message;
}

export function ProtocolSources({ online }: { online: boolean }) {
  const [sources, setSources] = useState<ProtocolSource[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [busy, setBusy] = useState<Record<string, boolean>>({});
  const [cardError, setCardError] = useState<Record<string, string>>({});

  async function load() {
    setLoading(true);
    setLoadError("");
    try {
      setSources(await listProtocolSources());
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "协议来源读取失败。");
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!online) {
      setLoading(false);
      return;
    }
    void load();
  }, [online]);

  async function update(source: ProtocolSource, branch: string) {
    if (!online || busy[source.sourceId]) return;
    setBusy(current => ({ ...current, [source.sourceId]: true }));
    setCardError(current => ({ ...current, [source.sourceId]: "" }));
    setSources(current => current.map(item => item.sourceId === source.sourceId
      ? { ...item, branch, state: "updating" }
      : item));
    try {
      const updated = await updateProtocolSource(source.sourceId, branch);
      setSources(current => current.map(item => item.sourceId === source.sourceId ? updated : item));
      const failure = updated.state === "failed" ? updated.error : undefined;
      if (failure)
        setCardError(current => ({ ...current, [source.sourceId]: errorLabel(failure) }));
      else if (updated.state === "ready")
        toast(`${updated.name} 已更新到 ${branch}`, "ok");
    } catch (error) {
      setCardError(current => ({
        ...current,
        [source.sourceId]: error instanceof Error ? error.message : "协议更新失败。",
      }));
      try {
        setSources(await listProtocolSources());
      } catch {
        // The explicit error above already describes the failed update.
      }
    } finally {
      setBusy(current => ({ ...current, [source.sourceId]: false }));
    }
  }

  return (
    <section className="settings-section protocol-sources" aria-labelledby="settings-protocol">
      <div className="settings-section-head">
        <div>
          <h3 id="settings-protocol">协议</h3>
          <p className="settings-note">解码 protobuf 和生成 Mock 使用这些仓库的编译结果。</p>
        </div>
      </div>
      {!online && <p className="settings-note">引擎连接后显示协议来源。</p>}
      {online && loading && <Skeleton lines={3} />}
      {online && !loading && loadError && <p className="settings-error" role="alert">{loadError}</p>}
      {online && !loading && !loadError && !sources.length && <p className="settings-note">插件还没有协议来源。</p>}
      {online && !loading && sources.length > 0 && <div className="protocol-source-list">
        {sources.map(source => {
          const state = busy[source.sourceId] ? stateView.updating : stateView[source.state];
          const updating = !!busy[source.sourceId] || source.state === "updating";
          const error = cardError[source.sourceId] ||
            (source.state === "failed" && source.error
              ? errorLabel(source.error)
              : "");
          return <article className="protocol-source-card" key={source.pluginId + ":" + source.sourceId}>
            <div className="protocol-source-main">
              <div className="protocol-source-title">
                <strong>{source.name}</strong>
                <Badge tone={state.tone}>{state.label}</Badge>
              </div>
              <p className="protocol-source-repository" title={source.repository}>{source.repository}</p>
              <div className="protocol-source-meta">
                <span className="mono" title={source.commit}>{source.commit ? source.commit.slice(0, 8) : "—"}</span>
                <span>{compiledLabel(source.compiledAt)}</span>
                <span>{source.pluginId}</span>
              </div>
              {error && <p className="settings-error" role="alert">{error}</p>}
            </div>
            <div className="protocol-source-actions">
              <label className="protocol-branch">
                <GitBranch size={16} strokeWidth={1.75} aria-hidden="true" />
                <select
                  aria-label={`${source.name} 分支`}
                  value={source.branch}
                  disabled={updating || !online}
                  onChange={event => void update(source, event.target.value)}
                >
                  {(source.branches.includes(source.branch) ? source.branches : [source.branch, ...source.branches]).filter(Boolean).map(branch =>
                    <option value={branch} key={branch}>{branch}</option>)}
                </select>
              </label>
              <Button
                size="sm"
                variant="secondary"
                icon={<RefreshCw size={16} strokeWidth={1.75} />}
                disabled={updating || !online}
                onClick={() => void update(source, source.branch)}
              >
                {updating ? "更新中…" : "更新"}
              </Button>
            </div>
          </article>;
        })}
      </div>}
    </section>
  );
}
