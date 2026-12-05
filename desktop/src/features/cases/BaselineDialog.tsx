import { useEffect, useMemo, useState } from "react";
import { Image as ImageIcon } from "lucide-react";
import { Button, Dialog, Field, Skeleton } from "../../ui";
import { caseApi } from "./api";
import { getRun, type RunCell } from "../../run-submission";

interface CellRow {
  id: string;
  label: string;
  failedStep?: number;
}

function cellsOf(cells: RunCell[] | undefined, casePath = ""): CellRow[] {
  return (cells ?? []).flatMap((cell, index) => {
    const caseId = cell.caseId ?? "";
    const deviceId = cell.deviceId ?? "";
    const rowPath = cell.casePath ?? caseId.split("#")[0];
    if (casePath && caseId && rowPath !== casePath) return [];
    const id = [caseId, deviceId].filter(Boolean).join("/") || `cell-${index}`;
    const label = [caseId && caseId.split("/").pop(), deviceId].filter(Boolean).join(" · ") || `格 ${index + 1}`;
    return [{ id, label, failedStep: cell.failedStep && cell.failedStep > 0 ? cell.failedStep : undefined }];
  });
}

export function BaselineDialog({
  open,
  onClose,
  workspace,
  path,
  runId,
  online,
  onSaved,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  runId: string;
  online: boolean;
  onSaved: (file: string) => void;
}) {
  const [run, setRun] = useState<Awaited<ReturnType<typeof getRun>>>();
  const [cellId, setCellId] = useState("");
  const [step, setStep] = useState("0");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setRun(undefined);
    setCellId("");
    setStep("0");
    setError("");
    if (!runId || !online) return;
    let active = true;
    setLoading(true);
    void getRun(workspace, runId)
      .then(value => {
        if (!active) return;
        setRun(value);
        const result = value.result as { cells?: RunCell[] } | null | undefined;
        const first = cellsOf(result?.cells, path)[0];
        if (first) {
          setCellId(first.id);
          setStep(String(first.failedStep ?? 0));
        }
      })
      .catch(cause => {
        if (active) setError(cause instanceof Error ? cause.message : "读取运行结果失败");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => { active = false; };
  }, [open, runId, workspace, online, path]);

  const cells = useMemo(
    () => cellsOf((run?.result as { cells?: RunCell[] } | null | undefined)?.cells, path),
    [run, path],
  );

  async function save() {
    if (!runId || !cellId || saving) return;
    const parsed = Number(step);
    if (!Number.isInteger(parsed) || parsed < 0) {
      setError("步骤序号必须是非负整数。");
      return;
    }
    setSaving(true);
    setError("");
    try {
      const result = await caseApi.baseline(workspace, path, runId, cellId, parsed);
      onSaved(result.file);
      onClose();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "设置基线失败");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="从运行设置基线"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            icon={<ImageIcon size={16} strokeWidth={1.75} />}
            disabled={!online || !runId || !cellId || saving}
            disabledReason={!runId ? "这个用例还没有运行记录" : !online ? "引擎未连接" : undefined}
            onClick={() => void save()}
          >{saving ? "保存中…" : "设为基线"}</Button>
        </>
      }
    >
      <div className="case-dialog-stack">
        <p className="case-muted-line">基线保存在用例同级的 <code>__baselines__/</code> 目录。</p>
        {loading && <Skeleton lines={3} />}
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {!loading && runId && (
          <>
            <Field label="运行" hint={runId}>
              <input value={runId} readOnly />
            </Field>
            <Field label="结果格">
              <select value={cellId} onChange={event => {
                setCellId(event.target.value);
                const cell = cells.find(item => item.id === event.target.value);
                if (cell?.failedStep !== undefined) setStep(String(cell.failedStep));
              }}>
                {cells.length
                  ? cells.map(cell => <option key={cell.id} value={cell.id}>{cell.label}</option>)
                  : <option value="">这次运行没有结果格</option>}
              </select>
            </Field>
            <Field label="步骤" hint="失败步骤或任意已截图的步骤序号">
              <input type="number" min={0} value={step} onChange={event => setStep(event.target.value)} />
            </Field>
          </>
        )}
      </div>
    </Dialog>
  );
}
