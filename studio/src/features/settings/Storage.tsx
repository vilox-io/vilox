import { useEffect, useState } from "react";
import { FolderCog, RefreshCw, Trash2 } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { StorageStatus } from "../../generated/protocol";
import { Button, Input, toast } from "../../ui";
import { RunManagement } from "../RunManagement";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function formatBytes(value: number) {
  if (!Number.isFinite(value)) return "—";
  if (value >= 1024 ** 3) return (value / 1024 ** 3).toFixed(value >= 10 * 1024 ** 3 ? 1 : 2) + " GB";
  if (value >= 1024 ** 2) return (value / 1024 ** 2).toFixed(1) + " MB";
  if (value >= 1024) return (value / 1024).toFixed(1) + " KB";
  return value + " B";
}

function daysInput(value: number) {
  return String(value || 7);
}

function gigabytesInput(bytes: number) {
  return String(bytes / 1024 ** 3);
}

export function Storage() {
  const { online, setError, refreshRuns } = useStudio();
  const [status, setStatus] = useState<StorageStatus>();
  const [retentionDays, setRetentionDays] = useState("7");
  const [maxGigabytes, setMaxGigabytes] = useState("10");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [cleaning, setCleaning] = useState(false);
  const [managingWorkspace, setManagingWorkspace] = useState("");

  function show(result: StorageStatus) {
    setStatus(result);
    setRetentionDays(daysInput(result.settings.retentionDays));
    setMaxGigabytes(gigabytesInput(result.settings.maxBytes));
  }

  async function read() {
    if (!online) return;
    setLoading(true);
    setError("");
    try {
      show(await call("engine.storageStatus", "", {}));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (online) void read();
  }, [online]);

  const days = Number(retentionDays);
  const maxBytes = Math.round(Number(maxGigabytes) * 1024 ** 3);
  const daysError = !Number.isInteger(days) || days < 1 || days > 3650 ? "保留天数须为 1 到 3650 的整数" : "";
  const sizeError = !Number.isSafeInteger(maxBytes) || maxBytes < 1024 ** 2 ? "请填写有效的容量上限，最小为 1 MB" : "";
  const invalid = daysError || sizeError;

  async function save() {
    if (!status || invalid || saving || cleaning) return;
    setSaving(true);
    setError("");
    try {
      show(await call("engine.storageSet", "", {
        ...(days !== status.settings.retentionDays ? { retentionDays: days } : {}),
        ...(maxBytes !== status.settings.maxBytes ? { maxBytes } : {}),
      }));
      toast("存储保留策略已保存", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSaving(false);
    }
  }

  async function cleanup() {
    setCleaning(true);
    setError("");
    try {
      show(await call("engine.storageCleanup", "", {}));
      toast("已完成一次运行产物清理", "ok");
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setCleaning(false);
    }
  }

  const busy = saving || cleaning;

  return (
    <section className="settings-section" aria-label="存储">
      <div className="settings-section-head">
        <div>
          <h3>存储</h3>
          <p className="settings-note">自动清理已结束运行留下的截图、日志、抓包和复现输入。运行历史读取 runs/ 目录本身，清理后对应记录会从列表消失。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
          <Button variant="secondary" size="sm" icon={<Trash2 size={16} strokeWidth={1.75} />} disabled={!online || busy} onClick={() => void cleanup()}>
            立即清理
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后管理运行产物保留策略。</p>
      ) : (
        <div className="settings-stack">
          <div className="settings-group">
            <span className="settings-group-label">自动清理</span>
            <div className="settings-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">保留天数</span>
                  <span className="settings-row-note">按 run.json 的完成时间判断；缺少完成时间的记录不按年龄删除，但容量超限时会排在有完成时间的记录之后参与清理。默认 7 天。</span>
                </div>
                <div className="settings-row-control">
                  <Input value={retentionDays} inputMode="numeric" disabled={busy} aria-label="保留天数" aria-invalid={!!daysError} onChange={event => setRetentionDays(event.target.value)} />
                </div>
              </div>
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">容量上限（GB）</span>
                  <span className="settings-row-note">所有应用的运行记录合计超过该值时，从最旧的已结束运行开始删除，直到低于上限。默认 10 GB。</span>
                </div>
                <div className="settings-row-control">
                  <Input value={maxGigabytes} inputMode="decimal" disabled={busy} aria-label="容量上限（GB）" aria-invalid={!!sizeError} onChange={event => setMaxGigabytes(event.target.value)} />
                </div>
              </div>
              <div className="settings-row settings-row--note">
                <span className="settings-row-note">正在运行、排队中或未写入终态的运行不会被删除。</span>
              </div>
              <div className="settings-actions">
                {invalid && <span className="ui-field-error" role="alert">{invalid}</span>}
                <Button variant="primary" disabled={busy || !status} disabledReason={invalid || undefined} onClick={() => void save()}>
                  {saving ? "..." : "保存"}
                </Button>
              </div>
            </div>
          </div>

          <div className="settings-group">
            <span className="settings-group-label">当前占用</span>
            <div className="settings-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">运行产物总计</span>
                  <span className="settings-row-note">{status ? `${status.runCount} 个运行目录` : "—"}</span>
                </div>
                <strong>{formatBytes(status?.totalBytes ?? 0)}</strong>
              </div>
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">上次清理</span>
                  <span className="settings-row-note">
                    {status?.lastCleanupAt
                      ? `${new Date(status.lastCleanupAt).toLocaleString("zh-CN")}，删除 ${status.lastCleanupRemovedRuns} 个运行，释放 ${formatBytes(status.lastCleanupFreedBytes)}`
                      : "还没有完成过清理"}
                  </span>
                </div>
              </div>
              {status?.workspaces?.length ? (
                <div className="settings-workspace-usage">
                  {status.workspaces.map(item => (
                    <div className="settings-workspace-usage-row" key={item.workspaceId}>
                      <div className="settings-row-copy">
                        <span className="settings-row-title">{item.name || item.workspaceId}</span>
                        <span className="settings-row-note">{formatBytes(item.bytes)} / {item.runs} 个运行</span>
                      </div>
                      <Button
                        variant="secondary"
                        size="sm"
                        icon={<FolderCog size={15} strokeWidth={1.75} />}
                        disabled={!online || busy}
                        onClick={() => setManagingWorkspace(item.workspaceId)}
                      >
                        管理运行
                      </Button>
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
          </div>
        </div>
      )}
      <RunManagement
        workspaceId={managingWorkspace}
        workspaceName={status?.workspaces.find(item => item.workspaceId === managingWorkspace)?.name}
        open={Boolean(managingWorkspace)}
        online={online}
        onClose={() => setManagingWorkspace("")}
        onChanged={result => {
          if (result.removed.length) {
            void read();
            void refreshRuns();
          }
        }}
      />
    </section>
  );
}
