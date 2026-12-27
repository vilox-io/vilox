import { useEffect, useRef, useState } from "react";
import { call } from "../../bridge";
import { Button, Field, toast } from "../../ui";
import { friendlyError } from "./app-management";

export function WorkspaceCaptureHosts({
  workspaceId,
  workspaceName,
  online,
}: {
  workspaceId: string;
  workspaceName: string;
  online: boolean;
}) {
  const [hosts, setHosts] = useState("");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const request = useRef(0);

  useEffect(() => {
    const current = ++request.current;
    setHosts("");
    setError("");
    setSaving(false);
    if (!online || !workspaceId) {
      setLoading(false);
      return;
    }
    setLoading(true);
    void call("env.hosts", workspaceId, {}).then(values => {
      if (request.current === current) setHosts(values.join("\n"));
    }).catch(reason => {
      if (request.current === current) setError(friendlyError(reason, "读取抓包范围失败。"));
    }).finally(() => {
      if (request.current === current) setLoading(false);
    });
    return () => {
      if (request.current === current) request.current++;
    };
  }, [online, workspaceId]);

  async function save() {
    if (!workspaceId || loading || saving) return;
    const current = request.current;
    setSaving(true);
    setError("");
    try {
      const values = hosts.split("\n").map(value => value.trim()).filter(Boolean);
      const saved = await call("env.hosts", workspaceId, { hosts: values });
      if (request.current !== current) return;
      setHosts(saved.join("\n"));
      toast(`已保存工作区「${workspaceName}」的抓包范围`, "ok");
    } catch (reason) {
      if (request.current === current) setError(friendlyError(reason, "保存抓包范围失败。"));
    } finally {
      if (request.current === current) setSaving(false);
    }
  }

  return (
    <section className="settings-section wm-capture" aria-labelledby="wm-capture-title">
      <div className="settings-section-head wm-section-head">
        <div>
          <h3 id="wm-capture-title">工作区抓包范围</h3>
          <p className="settings-note">配置「{workspaceName}」工作区需要记录的请求。工作区内所有应用共用此范围；其他目标直接放行；启用的 Mock 规则也会捕获其匹配的请求。</p>
          <p className="settings-note">HTTPS 必须先按域名解密才能判断路径。同一域名的其他 HTTPS 请求也会经过 Vilox 证书，但不会被记录。</p>
          <p className="settings-note">已有的域名或域名通配符会匹配该域名的所有路径；要缩小范围，请改为具体 URL。</p>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后可配置当前工作区的抓包范围。</p>
      ) : (
        <div className="settings-form" aria-busy={loading}>
          <Field label="目标 URL" hint="一行一个；路径末尾加 * 匹配前缀。不写查询参数时匹配所有查询参数。留空只抓启用的 Mock。">
            <textarea
              value={hosts}
              disabled={loading || saving}
              spellCheck={false}
              placeholder={loading ? "正在读取抓包范围…" : "https://api.example.com/search\nhttps://api.example.com/items/*"}
              onChange={event => {
                setHosts(event.target.value);
                setError("");
              }}
            />
          </Field>
          {error && <span className="ui-field-error" role="alert">{error}</span>}
          <div className="settings-actions">
            <Button variant="primary" disabled={loading || saving} onClick={() => void save()}>
              {saving ? "保存中…" : "保存抓包范围"}
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
