import { useEffect, useMemo, useState } from "react";
import { Image as ImageIcon } from "lucide-react";
import { Button, Dialog, Field, Skeleton } from "../../ui";
import { caseApi } from "./api";
import { getRun, type RunCell } from "../../run-submission";

interface CellRow {
  id: string;
  cellId: string;
  attempt: number;
  label: string;
  failedStep?: number;
}

function cellsOf(cells: RunCell[] | undefined, casePath = ""): CellRow[] {
  return (cells ?? []).flatMap(cell => {
    if (!cell.attempt || (cell.casePath ?? cell.caseId.split("#")[0]) !== casePath) return [];
    if (cell.status !== "passed" && cell.status !== "failed") return [];
    const cellId = `${cell.caseId}/${cell.deviceId}`;
    const label = `${cell.title || cell.caseId} · ${cell.deviceId} · 第 ${cell.attempt} 次`;
    return [{ id: `${cellId}/${cell.attempt}`, cellId, attempt: cell.attempt, label, failedStep: cell.failedStep }];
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
        const first = cellsOf(value.result?.cells, path)[0];
        if (first) {
          setCellId(first.id);
          setStep(String(first.failedStep || 1));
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
    () => cellsOf(run?.result?.cells, path),
    [run, path],
  );

  async function save() {
    const selected = cells.find(cell => cell.id === cellId);
    if (!runId || !selected || saving) return;
    const parsed = Number(step);
    if (!Number.isInteger(parsed) || parsed < 1) {
      setError("步骤序号必须是正整数。");
      return;
    }
    setSaving(true);
    setError("");
    try {
      const result = await caseApi.baseline(workspace, path, runId, selected.cellId, parsed, selected.attempt);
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
                setStep(String(cell?.failedStep || 1));
              }}>
                {cells.length
                  ? cells.map(cell => <option key={cell.id} value={cell.id}>{cell.label}</option>)
                  : <option value="">这次运行没有结果格</option>}
              </select>
            </Field>
            <Field label="步骤" hint="失败步骤或任意已截图的步骤序号">
              <input type="number" min={1} value={step} onChange={event => setStep(event.target.value)} />
            </Field>
          </>
        )}
      </div>
    </Dialog>
  );
}
