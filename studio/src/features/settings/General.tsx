import { Copy, RefreshCw } from "lucide-react";
import { useEngineStatus } from "./useEngineStatus";
import { Button, toast } from "../../ui";

export function General() {
  const { online, status, loading, error, read } = useEngineStatus("general");
  const stateRoot = status?.stateRoot?.trim() ? status.stateRoot : undefined;

  async function copyStateRoot() {
    if (!stateRoot) return;
    try {
      await navigator.clipboard.writeText(stateRoot);
      toast("已复制路径", "ok");
    } catch {
      toast("复制失败，请手动选取路径", "err");
    }
  }

  return (
    <section className="settings-section" aria-label="通用">
      <div className="settings-section-head">
        <h3>通用</h3>
        <div className="settings-actions">
          <Button variant="ghost" size="sm" icon={<RefreshCw size={16} strokeWidth={1.75} />} disabled={!online || loading} onClick={() => void read()}>
            刷新
          </Button>
        </div>
      </div>
      {error && <p className="ui-field-error" role="alert">{error}</p>}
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
                  <span className="settings-row-note">在运行 Engine 的电脑上执行以下命令。</span>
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
                  <code className="settings-row-path" title={stateRoot}>
                    {stateRoot ?? "—"}
                  </code>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  icon={<Copy size={15} strokeWidth={1.75} />}
                  disabled={!stateRoot}
                  onClick={() => void copyStateRoot()}
                >
                  复制路径
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
