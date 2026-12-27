import { useEffect, useState } from "react";
import { FolderOpen, RefreshCw } from "lucide-react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import type { EngineStatusView } from "../../studio-state";
import { Button, toast } from "../../ui";

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

/* 通用:这台机器上的 Engine——开机是否常驻、数据落在哪。这是用户
   对"vilox 在我电脑上到底是什么"的唯一入口,所以放在设置第一项。 */
export function General() {
  const { online, setError } = useStudio();
  const [status, setStatus] = useState<EngineStatusView>();
  const [loading, setLoading] = useState(false);

  async function read() {
    if (!online) return;
    setLoading(true);
    setError("");
    try {
      setStatus(await call("engine.status", "", {}));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (online) void read();
  }, [online]);

  return (
    <section className="settings-section" aria-label="通用">
      <div className="settings-section-head">
        <div>
          <h3>通用</h3>
          <p className="settings-note">这台机器上的 Engine:开机是否常驻、数据落在哪。</p>
        </div>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后显示通用设置。</p>
      ) : (
        <div className="settings-stack">
          <div className="settings-group">
            <span className="settings-group-label">启动</span>
            <div className="settings-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">登录后自动启动 Engine</span>
                  <span className="settings-row-note">登录服务由本机 CLI 管理。请在运行 Engine 的电脑上打开终端。</span>
                  <span className="settings-row-note">查看状态 <code>vilox service status</code></span>
                  <span className="settings-row-note">开启 <code>vilox service install</code></span>
                  <span className="settings-row-note">关闭并停止 Engine <code>vilox service uninstall</code></span>
                </div>
              </div>
            </div>
          </div>

          <div className="settings-group">
            <span className="settings-group-label">本地数据</span>
            <div className="settings-card">
              <div className="settings-row">
                <div className="settings-row-copy">
                  <span className="settings-row-title">数据位置</span>
                  <code className="settings-row-path">{status?.stateRoot ?? "—"}</code>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  icon={<FolderOpen size={15} strokeWidth={1.75} />}
                  onClick={() => {
                    toast("请在访达中打开:" + (status?.stateRoot ?? ""), "info");
                  }}
                >
                  打开目录
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
