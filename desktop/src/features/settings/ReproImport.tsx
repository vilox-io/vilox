import { useState } from "react";
import { FileArchive, PlayCircle } from "lucide-react";
import { Button, Dialog, toast } from "../../ui";
import { useStudio } from "../../StudioContext";
import { call } from "../../bridge";
import type { NetworkEnvironmentSelection, ReproImportResult } from "../../generated/protocol";
import { AttemptOutcome } from "../Runs";
import {
  activateMockScene,
  getMockLibrary,
  importRepro,
  pickReproZip,
} from "./rpc";

function environmentLabel(selection?: NetworkEnvironmentSelection) {
  if (!selection) return "未设置";
  return [selection.environment.toUpperCase(), selection.color ? `染色 ${selection.color}` : ""].filter(Boolean).join(" · ");
}

function environmentRows(selection?: NetworkEnvironmentSelection) {
  return Object.entries(selection?.overrides ?? {});
}

export function ReproImport({ workspace, online }: { workspace: string; online: boolean }) {
  const { refresh } = useStudio();
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<ReproImportResult | null>(null);
  const [using, setUsing] = useState(false);
  const [used, setUsed] = useState(false);

  async function pickAndImport() {
    if (!online || busy) return;
    setBusy(true);
    setError("");
    try {
      const path = await pickReproZip();
      if (!path) return;
      const imported = await importRepro(workspace, path);
      setResult(imported);
      setUsed(false);
      setOpen(true);
      toast(`已导入 ${imported.caseIds.length} 个用例`, "ok");
      void refresh(["drafts", "versions"]);
    } catch (reason) {
      setResult(null);
      setError(reason instanceof Error ? reason.message : "复现包导入失败。");
      setOpen(true);
    } finally {
      setBusy(false);
    }
  }

  async function useSceneAndEnvironment() {
    if (!result || using) return;
    setUsing(true);
    setError("");
    try {
      const library = await getMockLibrary(workspace);
      await activateMockScene(workspace, library.scenesHash, result.sceneId);
      const selection = result.environmentSelection;
      if (selection) {
        await call("network.environment.set", workspace, {
          pluginId: selection.pluginId,
          environment: selection.environment,
          ...(selection.color ? { color: selection.color } : {}),
          ...(Object.keys(selection.overrides ?? {}).length ? { overrides: selection.overrides } : {}),
        });
      }
      setUsed(true);
      toast("已切换到导入的场景和环境", "ok");
      void refresh();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "切换场景或环境失败。");
    } finally {
      setUsing(false);
    }
  }

  return <>
    <Button
      variant="secondary"
      icon={<FileArchive size={16} strokeWidth={1.75} />}
      disabled={!online || busy}
      onClick={() => void pickAndImport()}
    >{busy ? "正在导入…" : "导入复现包"}</Button>
    <Dialog
      open={open}
      onClose={() => setOpen(false)}
      title="导入复现包"
      footer={<>
        <Button variant="secondary" onClick={() => setOpen(false)}>关闭</Button>
        {result && <Button
          variant="primary"
          icon={<PlayCircle size={16} strokeWidth={1.75} />}
          disabled={using || used}
          onClick={() => void useSceneAndEnvironment()}
        >{used ? "已使用该场景和环境" : using ? "正在切换…" : "使用这个场景和环境"}</Button>}
      </>}
    >
      <div className="repro-import-result">
        {error && <p className="settings-error" role="alert">{error}</p>}
        {result && <>
          <div className="repro-import-overview">
            <section>
              <h4>导入的用例</h4>
              {result.caseIds.length
                ? <ul className="repro-case-list">{result.caseIds.map(caseId =>
                  <li key={caseId}><code>{caseId}</code></li>)}</ul>
                : <p className="settings-note">复现包没有包含用例。</p>}
            </section>
            <dl className="repro-import-facts">
              <div><dt>场景</dt><dd><code>{result.sceneId}</code></dd></div>
              <div><dt>环境</dt><dd>{environmentLabel(result.environmentSelection)}</dd></div>
            </dl>
            {!!environmentRows(result.environmentSelection).length && <section>
              <h4>环境覆盖</h4>
              <dl className="repro-environment-list">
                {environmentRows(result.environmentSelection).map(([name, value]) =>
                  <div key={name}><dt><code>{name}</code></dt><dd>{value}</dd></div>)}
              </dl>
            </section>}
          </div>
          <section className="repro-import-attempt">
            <h4>原运行的失败详情</h4>
            <p className="settings-note">复现包不包含截图和录屏，检查与指标来自导入的尝试记录。</p>
            <AttemptOutcome attempt={result.attempt} />
          </section>
        </>}
      </div>
    </Dialog>
  </>;
}
