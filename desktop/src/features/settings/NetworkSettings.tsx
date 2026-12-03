import { useEffect, useState } from "react";
import { RotateCcw } from "lucide-react";
import { Button, toast } from "../../ui";
import { listPlugins, updateCaptureHosts } from "./rpc";

export function NetworkSettings({
  workspace,
  online,
  captureHosts,
}: {
  workspace: string;
  online: boolean;
  captureHosts: string[];
}) {
  const [hosts, setHosts] = useState(captureHosts.join("\n"));
  const [suggested, setSuggested] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setHosts(captureHosts.join("\n"));
  }, [workspace, captureHosts]);

  useEffect(() => {
    if (!online) {
      setSuggested([]);
      return;
    }
    void listPlugins().then(plugins => setSuggested([...new Set(plugins
      .filter(plugin => plugin.enabled)
      .flatMap(plugin => plugin.environment?.captureHosts ?? []))]))
      .catch(() => setSuggested([]));
  }, [online]);

  async function saveHosts() {
    if (!online || saving) return;
    setSaving(true);
    setError("");
    try {
      const list = [...new Set(hosts.split("\n").map(item => item.trim()).filter(Boolean))];
      await updateCaptureHosts(workspace, list);
      toast(list.length ? "抓包域名已保存" : "已改为抓取全部流量", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "抓包域名保存失败。");
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="settings-section network-settings" aria-labelledby="settings-network">
      <div className="settings-section-head">
        <div>
          <h3 id="settings-network">网络</h3>
          <p className="settings-note">环境在抓包页顶栏切换；这里设置需要解密的域名。</p>
        </div>
      </div>

      <div className="network-settings-group">
        <div className="settings-section-head">
          <div>
            <h4>抓包域名</h4>
            <p className="settings-note">为空时抓全部流量；其他 host 直接转发，不解密也不记录流量。</p>
          </div>
          <Button
            size="sm"
            variant="ghost"
            icon={<RotateCcw size={16} strokeWidth={1.75} />}
            disabledReason={!online ? "引擎未连接" : !suggested.length ? "插件没有推荐域名" : undefined}
            onClick={() => setHosts(suggested.join("\n"))}
          >使用插件推荐</Button>
        </div>
        <textarea
          className="network-host-editor"
          aria-label="抓包域名"
          value={hosts}
          placeholder={"*.example.com\napi.example.com"}
          onChange={event => setHosts(event.target.value)}
        />
        {error && <p className="settings-error" role="alert">{error}</p>}
        <div className="settings-actions">
          <Button
            size="sm"
            variant="secondary"
            disabledReason={!online ? "引擎未连接" : undefined}
            disabled={saving}
            onClick={() => void saveHosts()}
          >{saving ? "保存中…" : "保存抓包域名"}</Button>
          <span className="settings-note">{hosts.trim() ? "按行匹配，支持 *." : "当前为空，抓取全部流量。"}</span>
        </div>
      </div>

      <div className="network-settings-group">
        <div>
          <h4>代理地址</h4>
          <p className="settings-note">设备和 Mac 本机的代理地址显示在抓包页；点击地址即可复制，未准备时显示“代理地址待准备”。</p>
        </div>
      </div>
    </section>
  );
}
