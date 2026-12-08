import { useEffect, useState } from "react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import { Button, Field, toast } from "../../ui";

export function CaptureHosts() {
  const { online, workspace, setError } = useStudio();
  const [hosts, setHosts] = useState("");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setHosts("");
    if (!online || !workspace) return;
    let active = true;
    setLoading(true);
    void call("env.hosts", workspace, {}).then(values => {
      if (!active) return;
      setHosts(values.join("\n"));
    }).catch(reason => {
      if (active) setError(reason instanceof Error ? reason.message : String(reason));
    }).finally(() => {
      if (active) setLoading(false);
    });
    return () => { active = false; };
  }, [online, workspace]);

  async function save() {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      const values = hosts.split("\n").map(value => value.trim()).filter(Boolean);
      await call("env.hosts", workspace, { hosts: values });
      setHosts(values.join("\n"));
      toast("抓包范围已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="settings-section" aria-label="抓包范围">
      <div className="settings-section-head">
        <div>
          <h3>抓包范围</h3>
          <p className="settings-note">配置当前工作区需要记录的请求。其他目标直接放行；启用的 Mock 规则也会捕获其匹配的请求。</p>
          <p className="settings-note">HTTPS 必须先按域名解密才能判断路径。同一域名的其他 HTTPS 请求也会经过 Vilox 证书，但不会被记录。</p>
          <p className="settings-note">已有的域名或域名通配符会匹配该域名的所有路径；要缩小范围，请改为具体 URL。</p>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后配置抓包范围。</p>
      ) : (
        <div className="settings-form">
          <Field label="目标 URL" hint="一行一个；路径末尾加 * 匹配前缀。不写查询参数时匹配所有查询参数。留空只抓启用的 Mock。">
            <textarea
              value={hosts}
              disabled={loading || saving}
              spellCheck={false}
              placeholder={"https://api.example.com/search\nhttps://api.example.com/items/*"}
              onChange={event => setHosts(event.target.value)}
            />
          </Field>
          <div className="settings-actions">
            <Button
              variant="primary"
              disabled={loading || saving}
              onClick={() => void save()}
            >
              {saving ? "..." : "保存"}
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
