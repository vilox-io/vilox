import { useEffect, useState } from "react";
import { call } from "../../bridge";
import { useStudio } from "../../StudioContext";
import { Badge, Button, Field, toast } from "../../ui";

interface EnvironmentView {
  pluginId?: string;
  environment?: string;
  suggestedCaptureHosts?: string[];
  options?: Array<{ name?: string; value?: string }>;
}

export function CaptureHosts() {
  const { online, workspace, setError } = useStudio();
  const [hosts, setHosts] = useState("");
  const [environment, setEnvironment] = useState<EnvironmentView>();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setHosts("");
    setEnvironment(undefined);
    if (!online || !workspace) return;
    let active = true;
    setLoading(true);
    void Promise.all([
      call("env.hosts", workspace, {}) as Promise<string[]>,
      call("env.get", workspace, {}) as Promise<unknown>,
    ]).then(([values, status]) => {
      if (!active) return;
      setHosts(values.join("\n"));
      setEnvironment(status as EnvironmentView);
    }).catch(reason => {
      if (active) setError(reason instanceof Error ? reason.message : String(reason));
    }).finally(() => {
      if (active) setLoading(false);
    });
    return () => { active = false; };
  }, [online, workspace]);

  function suggested() {
    const values = environment?.suggestedCaptureHosts ?? [];
    if (values.length) setHosts(values.join("\n"));
  }

  async function save() {
    if (!workspace) return;
    setSaving(true);
    setError("");
    try {
      const values = hosts.split("\n").map(value => value.trim()).filter(Boolean);
      await call("env.hosts", workspace, { hosts: values });
      setHosts(values.join("\n"));
      toast("抓包域名已保存", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="settings-section" aria-label="抓包域名">
      <div className="settings-section-head">
        <div>
          <p className="settings-note">只解密并记录这些域名的请求；留空表示全部。</p>
        </div>
        {environment?.environment && (
          <div className="settings-actions">
            {environment.pluginId && <Badge tone="muted">{environment.pluginId}</Badge>}
            <Badge tone="info">{environment.environment}</Badge>
          </div>
        )}
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后配置抓包域名。</p>
      ) : (
        <div className="settings-form">
          <Field label="域名" hint="一行一个，支持 *.example.com；空白行会忽略。">
            <textarea
              value={hosts}
              disabled={loading || saving}
              spellCheck={false}
              placeholder="*.biliapi.com"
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
            {!!environment?.suggestedCaptureHosts?.length && (
              <Button variant="secondary" disabled={loading || saving} onClick={suggested}>
                填入建议域名
              </Button>
            )}
            <span className="settings-note">当前环境：{environment?.environment ?? "未设置"}</span>
          </div>
        </div>
      )}
    </section>
  );
}
