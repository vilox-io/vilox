import { useEffect, useState } from "react";
import { RefreshCw, Square } from "lucide-react";
import pkg from "../../../package.json";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { EngineStatusView } from "../../studio-state";
import type { UpdateStatus } from "../../generated/protocol";
import { Button, Dialog, StatusDot, toast } from "../../ui";

function phaseLabel(phase?: string) {
  if (!phase) return "状态未知";
  if (phase === "ready" || phase === "running") return "运行中";
  if (phase === "closing") return "停止中";
  if (phase === "stopped") return "已停止";
  return "空闲";
}

function updateLabel(update: UpdateStatus | undefined, loading: boolean) {
  if (loading) return "正在读取更新状态";
  if (!update) return "更新状态未知";
  if (update.state === "ready") return "新版本待生效 " + (update.version ?? "");
  if (update.state === "checking") return "正在检查更新";
  if (update.state === "downloading") return "正在下载更新";
  if (update.state === "blocked") return "有会话在跑，更新待生效";
  return "未检查更新";
}

export function About() {
  const { online, setError } = useStudio();
  const [status, setStatus] = useState<EngineStatusView>();
  const [update, setUpdate] = useState<UpdateStatus>();
  const [loading, setLoading] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);

  async function read() {
    if (!online) return;
    setLoading(true);
    setError("");
    setUpdate(undefined);
    try {
      setStatus(await call("engine.status", "", {}));
      try {
        setUpdate(await call("engine.updateStatus", "", {}) as UpdateStatus);
      } catch (reason) {
        setError(reason instanceof Error ? reason.message : String(reason));
      }
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    setStatus(undefined);
    setUpdate(undefined);
    if (online) void read();
  }, [online]);

  async function stop() {
    setStopping(true);
    setError("");
    try {
      await call("engine.stop", "", {});
      setConfirmStop(false);
      setStatus(current => current ? { ...current, phase: "stopped" } : current);
      toast("引擎已停止", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setStopping(false);
    }
  }

  return (
    <section className="settings-section" aria-label="关于">
      <div className="settings-section-head">
        <div>
          <h3>关于与更新</h3>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示版本和状态。</p>
      ) : (
        <div className="settings-stack">
          <div className="settings-group">
            <div className="settings-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">Vilox Studio</span>
                  <span className="settings-row-note">v{pkg.version}</span>
                </div>
                <span className="settings-row-note settings-about-update">{updateLabel(update, loading)}</span>
              </div>
            </div>
          </div>

          <div className="settings-group">
            <span className="settings-group-label">本机 Engine</span>
            <div className="settings-engine-summary">
              <div>
                <span>状态</span>
                <StatusDot tone={status?.phase === "ready" ? "ok" : status?.phase === "closing" ? "warn" : "muted"} label={phaseLabel(status?.phase)} />
              </div>
              <div>
                <span>实例</span>
                <code>{status?.runtimeId ?? "—"}</code>
              </div>
              <div>
                <span>进程</span>
                <strong>{status?.pid ?? "—"}</strong>
              </div>
              <div>
                <span>在途请求</span>
                <strong>{status?.inFlight ?? "—"}</strong>
              </div>
            </div>
            <div className="settings-card settings-definition-card">
              <dl className="settings-definition">
                <div>
                  <dt>运行中 Engine</dt>
                  <dd>
                    <code>{status?.version || "—"}</code>
                    {status?.buildId && <> · Build <code>{status.buildId}</code></>}
                  </dd>
                </div>
                <div>
                  <dt>已选 Runtime</dt>
                  <dd>
                    <code>{status?.selected?.version || "—"}</code>
                    {status?.selected?.buildId && <> · Build <code>{status.selected.buildId}</code></>}
                  </dd>
                </div>
                <div>
                  <dt>协议版本</dt>
                  <dd>{status?.protocolVersion ?? "—"}</dd>
                </div>
                <div>
                  <dt>Schema Hash</dt>
                  <dd><code>{status?.schemaHash ?? "—"}</code></dd>
                </div>
                <div>
                  <dt>状态目录</dt>
                  <dd><code>{status?.stateRoot ?? "—"}</code></dd>
                </div>
                <div>
                  <dt>Socket</dt>
                  <dd><code>{status?.socket ?? "—"}</code></dd>
                </div>
              </dl>
            </div>
            <p className="settings-note">运行 <code>vilox version</code> 查看产品版本，运行 <code>vilox status</code> 检查本机环境。</p>
          </div>

          <div className="settings-group">
            <span className="settings-group-label">危险操作</span>
            <div className="settings-card settings-danger-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">停止后将结束当前运行并断开设备连接。</span>
                </div>
                <Button
                  variant="danger"
                  icon={<Square size={16} strokeWidth={1.75} />}
                  disabled={stopping || status?.phase === "stopped"}
                  onClick={() => setConfirmStop(true)}
                >
                  停止引擎
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
      <Dialog
        open={confirmStop}
        onClose={() => setConfirmStop(false)}
        title="停止引擎"
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirmStop(false)}>取消</Button>
            <Button variant="danger" disabled={stopping} onClick={() => void stop()}>
              {stopping ? "..." : "停止"}
            </Button>
          </>
        }
      >
        <p>停止后当前运行和设备连接会结束，需要重新启动引擎才能继续。</p>
      </Dialog>
    </section>
  );
}
