import { useEffect, useState } from "react";
import { Copy, Download } from "lucide-react";
import { call } from "../../bridge";
import type { WorkspaceView } from "../../studio-state";
import { Button, toast } from "../../ui";
import { friendlyError } from "./app-management";

export function ApplicationTransfer({
  workspace,
  online,
}: {
  workspace?: WorkspaceView;
  online: boolean;
}) {
  const [exporting, setExporting] = useState(false);
  const [exportedPath, setExportedPath] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    setExportedPath("");
    setError("");
  }, [workspace?.workspaceId]);

  async function exportCurrent() {
    if (!workspace || exporting) return;
    setExporting(true);
    setError("");
    setExportedPath("");
    try {
      const result = await call("workspace.export", "", { workspaceId: workspace.workspaceId });
      setExportedPath(result.path);
      toast(`已导出工作区「${workspace.name}」的配置与用例`, "ok");
    } catch (reason) {
      setError(`导出失败 · ${friendlyError(reason, "请稍后重试。")}`);
    } finally {
      setExporting(false);
    }
  }

  function copyExportPath() {
    void navigator.clipboard.writeText(exportedPath)
      .then(() => toast("导出路径已复制", "ok"))
      .catch(() => toast("复制失败", "err"));
  }

  return (
    <section className="settings-section wm-transfer" aria-labelledby="wm-transfer-title">
      <div className="settings-section-head wm-section-head">
        <div>
          <h3 id="wm-transfer-title">导出工作区</h3>
          <p className="settings-note">导出当前工作区的配置、应用、用例和 Mock，便于备份或迁移到另一台电脑。</p>
        </div>
      </div>
      {!online ? (
        <p className="settings-offline-note">连接引擎后可导出工作区。</p>
      ) : (
        <div className="settings-form wm-transfer-form">
          <div className="wm-setting-row">
            <div className="wm-setting-copy">
              <strong>{workspace ? `导出「${workspace.name}」` : "导出工作区配置与用例"}</strong>
              <span>
                {workspace
                  ? "生成工作区备份包并返回本机路径。"
                  : "选择工作区后，可在此导出配置与用例。"}
              </span>
            </div>
            <Button
              variant="secondary"
              icon={<Download size={15} strokeWidth={1.8} />}
              disabled={!workspace || exporting}
              disabledReason={!workspace ? "还没有可导出的工作区" : undefined}
              onClick={() => void exportCurrent()}
            >
              {exporting ? "导出中…" : "导出"}
            </Button>
          </div>
          {exportedPath && (
            <div className="wm-export-path" role="status">
              <code title={exportedPath}>{exportedPath}</code>
              <Button
                size="sm"
                variant="ghost"
                icon={<Copy size={14} strokeWidth={1.8} />}
                onClick={copyExportPath}
              >
                复制路径
              </Button>
            </div>
          )}
          {error && <span className="ui-field-error" role="alert">{error}</span>}
        </div>
      )}
    </section>
  );
}
