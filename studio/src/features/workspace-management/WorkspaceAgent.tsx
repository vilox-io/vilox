import { useEffect, useRef, useState } from "react";
import { MessageSquare } from "lucide-react";
import { call } from "../../bridge";
import type { WorkspaceView } from "../../studio-state";
import { Banner, Button, Switch, toast } from "../../ui";
import { friendlyError } from "./app-management";

export function WorkspaceAgent({
  workspace,
  online,
  refreshWorkspaces,
}: {
  workspace: WorkspaceView;
  online: boolean;
  refreshWorkspaces: () => Promise<void>;
}) {
  const savedEnabled = workspace.agentDisabled !== true;
  const [enabled, setEnabled] = useState(savedEnabled);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const mounted = useRef(true);
  const currentWorkspace = useRef(workspace.workspaceId);
  currentWorkspace.current = workspace.workspaceId;

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    setEnabled(savedEnabled);
    setError("");
  }, [workspace.workspaceId, savedEnabled]);

  const dirty = enabled !== savedEnabled;

  async function save() {
    if (!online || saving || !dirty) return;
    const targetWorkspace = workspace.workspaceId;
    setSaving(true);
    setError("");
    try {
      await call("workspace.update", targetWorkspace, {
        workspaceId: targetWorkspace,
        agentDisabled: !enabled,
      });
      await refreshWorkspaces();
      if (mounted.current && currentWorkspace.current === targetWorkspace) {
        toast(enabled ? "已启用首页 Agent" : "已关闭首页 Agent", "ok");
      }
    } catch (reason) {
      if (mounted.current && currentWorkspace.current === targetWorkspace) {
        setError(friendlyError(reason, "保存首页 Agent 设置失败。"));
      }
    } finally {
      if (mounted.current) setSaving(false);
    }
  }

  return (
    <section className="settings-section wm-agent" aria-labelledby="wm-agent-title">
      <div className="settings-section-head wm-section-head">
        <div>
          <h3 id="wm-agent-title" style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
            <MessageSquare size={16} strokeWidth={1.75} aria-hidden="true" />
            首页 Agent
          </h3>
          <p className="settings-note">
            关闭后隐藏当前工作区首页的对话输入和会话推进操作，历史会话仍可只读查看。
            模型设置、显式授权的模型断言和手动调试不受影响；默认开启。
          </p>
        </div>
        <Button
          size="sm"
          variant="primary"
          disabled={!online || saving || !dirty}
          disabledReason={!online ? "引擎未连接" : !dirty ? "没有未保存的更改" : undefined}
          onClick={() => void save()}
        >
          {saving ? "保存中…" : "保存"}
        </Button>
      </div>
      <div className="wm-card">
        <Switch
          checked={enabled}
          disabled={!online || saving}
          onChange={value => {
            setEnabled(value);
            setError("");
          }}
          label="允许在本工作区使用首页 Agent"
        />
        {error && <Banner tone="err">{error}</Banner>}
      </div>
    </section>
  );
}
