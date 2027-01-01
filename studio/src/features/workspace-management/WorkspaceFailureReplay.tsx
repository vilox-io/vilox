import { useEffect, useState } from "react";
import { Film } from "lucide-react";
import { call } from "../../bridge";
import type { WorkspaceView } from "../../studio-state";
import { Badge, Banner, Button, Field, Input, Switch, toast } from "../../ui";
import { friendlyError } from "./app-management";

const DEFAULT_WINDOW_SECONDS = 12;
const MIN_WINDOW_SECONDS = 3;
const MAX_WINDOW_SECONDS = 60;

export function WorkspaceFailureReplay({
  workspace,
  online,
  refreshWorkspaces,
}: {
  workspace: WorkspaceView;
  online: boolean;
  refreshWorkspaces: () => Promise<void>;
}) {
  const savedEnabled = workspace.failureReplay?.enabled === true;
  const savedWindow = workspace.failureReplay?.windowSeconds ?? DEFAULT_WINDOW_SECONDS;
  const [enabled, setEnabled] = useState(savedEnabled);
  const [windowInput, setWindowInput] = useState(String(savedWindow));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setEnabled(savedEnabled);
    setWindowInput(String(savedWindow));
    setError("");
  }, [workspace.workspaceId, savedEnabled, savedWindow]);

  const parsedWindow = Number(windowInput);
  const windowValid = Number.isSafeInteger(parsedWindow)
    && parsedWindow >= MIN_WINDOW_SECONDS
    && parsedWindow <= MAX_WINDOW_SECONDS;
  const dirty = enabled !== savedEnabled || (windowValid && parsedWindow !== savedWindow);

  async function save() {
    if (!online || saving) return;
    if (!windowValid) {
      setError(`回溯窗口需在 ${MIN_WINDOW_SECONDS}–${MAX_WINDOW_SECONDS} 秒之间。`);
      return;
    }
    setSaving(true);
    setError("");
    try {
      await call("workspace.update", workspace.workspaceId, {
        workspaceId: workspace.workspaceId,
        failureReplay: {
          enabled,
          windowSeconds: parsedWindow,
        },
      });
      await refreshWorkspaces();
      toast("失败回溯设置已保存", "ok");
    } catch (reason) {
      setError(friendlyError(reason, "保存失败回溯设置失败。"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="wm-section" aria-labelledby="wm-replay-title">
      <div className="wm-section-head">
        <div>
          <h3 id="wm-replay-title" style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
            <Film size={16} strokeWidth={1.75} aria-hidden="true" />
            失败视频回溯
            <Badge tone="info">实验性</Badge>
          </h3>
          <p className="settings-note">
            仅对支持 H.264 画面流的设备生效（JPEG 设备不处理）。用例通过时不落盘，失败时零转码保存最近一段 MP4 回溯视频。
          </p>
        </div>
        <Button
          size="sm"
          variant="primary"
          disabled={!online || saving || !dirty || !windowValid}
          disabledReason={!online ? "引擎未连接" : !windowValid ? "请填写有效回溯时长" : !dirty ? "没有未保存的更改" : undefined}
          onClick={() => void save()}
        >
          {saving ? "保存中…" : "保存"}
        </Button>
      </div>
      <div className="wm-card">
        <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", justifyContent: "space-between", gap: 16 }}>
          <Switch
            checked={enabled}
            disabled={!online || saving}
            onChange={setEnabled}
            label="默认对本工作区的运行开启失败回溯（仅 H.264 设备）"
          />
          <div style={{ minWidth: 180 }}>
            <Field
              label="回溯窗口（秒）"
              hint={`默认 ${DEFAULT_WINDOW_SECONDS} 秒，范围 ${MIN_WINDOW_SECONDS}–${MAX_WINDOW_SECONDS} 秒`}
              error={windowValid ? undefined : `请输入 ${MIN_WINDOW_SECONDS} 到 ${MAX_WINDOW_SECONDS} 的整数秒数`}
            >
              <Input
                type="number"
                min={MIN_WINDOW_SECONDS}
                max={MAX_WINDOW_SECONDS}
                value={windowInput}
                disabled={!online || saving}
                onChange={event => {
                  setWindowInput(event.target.value);
                  setError("");
                }}
              />
            </Field>
          </div>
        </div>
        {error && <Banner tone="err">{error}</Banner>}
      </div>
    </section>
  );
}
