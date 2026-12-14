import { useEffect, useState } from "react";
import { Play, ShieldCheck } from "lucide-react";
import { Button, Drawer } from "../../ui";
import { caseApi, type CasePlatform, type DeviceLite } from "./api";
import { DeviceChoices } from "./DeviceChoices";
import { DeviceGroups } from "../device/DeviceGroups";

export function RunDrawer({
  open,
  onClose,
  workspace,
  path,
  platforms,
  devices,
  online,
  mode,
  onStarted,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  platforms: CasePlatform[];
  devices: DeviceLite[];
  online: boolean;
  mode: "run" | "qualify";
  onStarted: (runId: string) => void;
}) {
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setSelected([]);
    setError("");
    setBusy(false);
  }, [open, path]);

  async function submit() {
    if (!selected.length || busy) return;
    setBusy(true);
    setError("");
    try {
      const result = mode === "qualify"
        ? await caseApi.qualify(workspace, path, selected)
        : await caseApi.runStart(workspace, path, selected);
      onStarted(result.runId);
      onClose();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "启动失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={mode === "qualify" ? "验证用例" : "运行用例"}
      width={480}
      footer={
        <>
          <span className="case-footer-hint">{selected.length ? `${selected.length} 台设备` : "选择设备"}</span>
          <Button variant="secondary" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            icon={mode === "qualify" ? <ShieldCheck size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
            disabled={!online || !selected.length || busy}
            disabledReason={!online ? "引擎未连接" : !selected.length ? "先选择设备" : undefined}
            onClick={() => void submit()}
          >
            {busy ? "处理中…" : mode === "qualify" ? "验证" : "开始运行"}
          </Button>
        </>
      }
    >
      <div className="case-drawer-stack">
        <p className="case-drawer-copy">
          {mode === "qualify"
            ? "验证会在每台设备上连跑两次；最近一次验证全部通过才算已验证。"
            : "运行会按用例声明的平台和设备执行，每台设备一个队列。"}
        </p>
        <DeviceGroups
          devices={devices}
          selected={selected}
          platforms={platforms}
          onApply={setSelected}
        />
        <DeviceChoices
          devices={devices}
          selected={selected}
          platforms={platforms}
          onChange={setSelected}
        />
        {error && <p className="case-error-text" role="alert">{error}</p>}
      </div>
    </Drawer>
  );
}
