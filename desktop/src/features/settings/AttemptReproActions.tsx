import { useState } from "react";
import { Archive, FolderOpen, Save } from "lucide-react";
import { Button, Dialog, Field, toast } from "../../ui";
import {
  exportRepro,
  revealInFinder,
  sceneFromRecording,
} from "./rpc";

export function AttemptReproActions({
  workspace,
  runId,
  attemptId,
  online,
  compact = false,
}: {
  workspace: string;
  runId: string;
  attemptId: string;
  online: boolean;
  compact?: boolean;
}) {
  const [exporting, setExporting] = useState(false);
  const [path, setPath] = useState("");
  const [error, setError] = useState("");
  const [sceneOpen, setSceneOpen] = useState(false);
  const [sceneName, setSceneName] = useState(`复现-${runId.slice(0, 8)}`);
  const [savingScene, setSavingScene] = useState(false);
  const [sceneError, setSceneError] = useState("");

  async function exportPackage() {
    if (!online || exporting) return;
    setExporting(true);
    setError("");
    setPath("");
    try {
      const result = await exportRepro(workspace, runId, attemptId);
      setPath(result.path);
      toast("复现包已生成", "ok");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "复现包导出失败。");
    } finally {
      setExporting(false);
    }
  }

  async function reveal() {
    if (!path) return;
    try {
      await revealInFinder(path);
    } catch (reason) {
      toast(reason instanceof Error ? reason.message : "无法在 Finder 中显示。", "err");
    }
  }

  async function saveScene() {
    if (!online || savingScene || !sceneName.trim()) return;
    setSavingScene(true);
    setSceneError("");
    try {
      const result = await sceneFromRecording(workspace, runId, attemptId, sceneName.trim());
      toast(`已存为场景「${result.library.scenes.find(scene => scene.sceneId === result.sceneId)?.name ?? sceneName.trim()}」`, "ok");
      setSceneOpen(false);
    } catch (reason) {
      setSceneError(reason instanceof Error ? reason.message : "保存 Mock 场景失败。");
    } finally {
      setSavingScene(false);
    }
  }

  return (
    <div className={"attempt-repro-actions" + (compact ? " is-compact" : "")}>
      <Button
        size="sm"
        variant="secondary"
        icon={<Archive size={16} strokeWidth={1.75} />}
        disabled={!online || exporting}
        onClick={() => void exportPackage()}
      >{exporting ? "正在导出…" : "导出复现包"}</Button>
      <Button
        size="sm"
        variant="ghost"
        icon={<Save size={16} strokeWidth={1.75} />}
        disabled={!online}
        onClick={() => setSceneOpen(true)}
      >存为 Mock 场景</Button>
      {path && <div className="attempt-repro-path">
        <code title={path}>{path}</code>
        <Button
          size="sm"
          variant="ghost"
          icon={<FolderOpen size={16} strokeWidth={1.75} />}
          onClick={() => void reveal()}
        >在 Finder 中显示</Button>
      </div>}
      {error && <p className="settings-error" role="alert">{error}</p>}
      <Dialog
        open={sceneOpen}
        onClose={() => setSceneOpen(false)}
        title="存为 Mock 场景"
        footer={<>
          <Button variant="secondary" onClick={() => setSceneOpen(false)}>取消</Button>
          <Button
            variant="primary"
            disabled={savingScene || !sceneName.trim()}
            onClick={() => void saveScene()}
          >{savingScene ? "保存中…" : "保存场景"}</Button>
        </>}
      >
        <div className="attempt-scene-form">
          <p className="settings-note">把这次尝试录下的请求按 method + host + path 生成规则，并选中对应响应。</p>
          <Field label="场景名">
            <input value={sceneName} onChange={event => setSceneName(event.target.value)} />
          </Field>
          {sceneError && <p className="settings-error" role="alert">{sceneError}</p>}
        </div>
      </Dialog>
    </div>
  );
}
