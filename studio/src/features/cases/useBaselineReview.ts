import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { readEngineText } from "../../report-download";
import { cellDirectory, getRun, runFilePath, type RunCell, type RunStep } from "../../run-submission";
import { caseApi, type BaselineCandidate } from "./api";
import {
  baselineActionError,
  baselineCandidateId,
  baselineCaptureSelectorError,
  baselineProfileText,
  baselinePublishTargetError,
  baselineSelector,
} from "./baseline-review";

export interface BaselineDialogProps {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  runId: string;
  online: boolean;
  onSaved: (file: string) => void;
}

export interface BaselineCellRow {
  id: string;
  cellId: string;
  caseId: string;
  deviceId: string;
  attempt: number;
  label: string;
  failedStep?: number;
}

export interface BaselineReview {
  workspace: string;
  path: string;
  runId: string;
  online: boolean;
  cells: BaselineCellRow[];
  cellId: string;
  step: string;
  baselineKey: string;
  selectorKind: string;
  selectorValue: string;
  candidates: BaselineCandidate[];
  selected?: BaselineCandidate;
  selectedCell?: BaselineCellRow;
  publishTarget: string;
  replace: boolean;
  reason: string;
  loading: boolean;
  listing: boolean;
  busy: "" | "capture" | "approve" | "reject";
  error: string;
  profileText: string;
  sourceText: string;
  previewPath: string;
  previewCaption: string;
  cropNote: boolean;
  chooseCell: (id: string) => void;
  setStep: (value: string) => void;
  setBaselineKey: (value: string) => void;
  setSelectorKind: (value: string) => void;
  setSelectorValue: (value: string) => void;
  setPublishTarget: (value: string) => void;
  setReplace: (value: boolean) => void;
  setReason: (value: string) => void;
  selectCandidate: (id: string) => void;
  refresh: () => void;
  capture: () => void;
  approve: () => void;
  reject: () => void;
}

function cellsOf(cells: RunCell[] | undefined, casePath: string): BaselineCellRow[] {
  return (cells ?? []).flatMap(cell => {
    if (!cell.attempt || (cell.casePath ?? cell.caseId.split("#")[0]) !== casePath) return [];
    if (cell.status !== "passed" && cell.status !== "failed") return [];
    const cellId = `${cell.caseId}/${cell.deviceId}`;
    return [{
      id: `${cellId}/${cell.attempt}`,
      cellId,
      caseId: cell.caseId,
      deviceId: cell.deviceId,
      attempt: cell.attempt,
      label: `${cell.title || cell.caseId} · ${cell.deviceId} · 第 ${cell.attempt} 次`,
      failedStep: cell.failedStep,
    }];
  });
}

export function useBaselineReview({
  open,
  workspace,
  path,
  runId,
  online,
  onSaved,
}: BaselineDialogProps): BaselineReview {
  const [run, setRun] = useState<Awaited<ReturnType<typeof getRun>>>();
  const [cellId, setCellId] = useState("");
  const [step, setStep] = useState("1");
  const [baselineKey, setBaselineKey] = useState("");
  const [selectorKind, setSelectorKind] = useState("");
  const [selectorValue, setSelectorValue] = useState("");
  const [candidates, setCandidates] = useState<BaselineCandidate[]>([]);
  const [selectedId, setSelectedId] = useState("");
  const [publishTarget, setPublishTarget] = useState("");
  const [replace, setReplace] = useState(false);
  const [reason, setReason] = useState("");
  const [steps, setSteps] = useState<RunStep[]>([]);
  const [loading, setLoading] = useState(false);
  const [listing, setListing] = useState(false);
  const [busy, setBusy] = useState<BaselineReview["busy"]>("");
  const [error, setError] = useState("");
  const listTicket = useRef(0);

  const loadCandidates = useCallback(async (preferId = "") => {
    const ticket = ++listTicket.current;
    setListing(true);
    try {
      const items = await caseApi.listBaselineCandidates(workspace, path);
      if (ticket !== listTicket.current) return;
      setCandidates(items);
      setSelectedId(current => {
        if (preferId && items.some(item => baselineCandidateId(item) === preferId)) return preferId;
        if (current) return items.some(item => baselineCandidateId(item) === current) ? current : "";
        return baselineCandidateId(items[0]) || "";
      });
    } catch (cause) {
      if (ticket === listTicket.current) setError(baselineActionError(cause, "读取候选失败"));
    } finally {
      if (ticket === listTicket.current) setListing(false);
    }
  }, [path, workspace]);

  useEffect(() => {
    if (!open) return;
    let active = true;
    const close = () => { active = false; listTicket.current++; };
    setRun(undefined);
    setCellId("");
    setStep("1");
    setBaselineKey("");
    setSelectorKind("");
    setSelectorValue("");
    setPublishTarget("");
    setReplace(false);
    setReason("");
    setCandidates([]);
    setSelectedId("");
    setError("");
    if (!online) {
      setLoading(false);
      setError("引擎未连接");
      return close;
    }
    void loadCandidates();
    if (!runId) {
      setLoading(false);
      return close;
    }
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
    return close;
  }, [loadCandidates, online, open, path, runId, workspace]);

  const cells = useMemo(() => cellsOf(run?.result?.cells, path), [path, run]);
  const selectedCell = cells.find(cell => cell.id === cellId);
  const selected = candidates.find(item => item.casePath === path && baselineCandidateId(item) === selectedId);

  useEffect(() => {
    if (!open || selected || !runId || !selectedCell) {
      setSteps([]);
      return;
    }
    let active = true;
    const file = `${cellDirectory(runId, selectedCell)}/steps.jsonl`;
    void readEngineText(workspace, file)
      .then(text => {
        if (!active) return;
        const parsed: RunStep[] = [];
        for (const line of text.split(/\r?\n/)) {
          if (!line.trim()) continue;
          parsed.push(JSON.parse(line) as RunStep);
        }
        setSteps(parsed);
      })
      .catch(() => {
        if (active) setSteps([]);
      });
    return () => { active = false; };
  }, [open, runId, selected, selectedCell, workspace]);

  const stepNumber = Number(step);
  const stepShot = steps.find(item => item.index === stepNumber)?.screenshot;
  const stepPath = selectedCell && stepShot && runId ? runFilePath(runId, selectedCell, stepShot) : "";
  const source = selected?.source;
  const sourceText = selected
    ? `运行 ${source?.runId || "—"} · 步骤 ${source?.step ?? "—"} · 设备 ${source?.deviceId || "—"} · 第 ${source?.attempt ?? "—"} 次`
      + (source?.appId ? ` · 应用 ${source.appId}` : "")
    : `运行 ${runId || "无"} · 步骤 ${step || "—"} · 设备 ${selectedCell?.deviceId || "—"}`;

  function chooseCell(id: string) {
    selectCandidate("");
    setSteps([]);
    setCellId(id);
    const cell = cells.find(item => item.id === id);
    setStep(String(cell?.failedStep || 1));
  }

  function selectCandidate(id: string) {
    setSelectedId(id);
    setPublishTarget("");
    setReplace(false);
    setReason("");
    setError("");
  }

  async function capture() {
    if (!online || !runId || !selectedCell || busy) return;
    const parsed = Number(step);
    if (!Number.isInteger(parsed) || parsed < 1) {
      setError("步骤序号必须是正整数。");
      return;
    }
    const selectorError = baselineCaptureSelectorError(selectorKind, selectorValue);
    if (selectorError) {
      setError(selectorError);
      return;
    }
    const ticket = listTicket.current;
    setBusy("capture");
    setError("");
    try {
      const result = await caseApi.captureBaselineCandidate(workspace, {
        path,
        runId,
        cellId: selectedCell.cellId,
        step: parsed,
        attempt: selectedCell.attempt,
        baseline: baselineKey,
        selector: baselineSelector(selectorKind, selectorValue),
      });
      if (ticket !== listTicket.current) return;
      selectCandidate(result.candidateId);
      await loadCandidates(result.candidateId);
    } catch (cause) {
      setError(baselineActionError(cause, "采集候选失败"));
    } finally {
      setBusy("");
    }
  }

  async function approve() {
    const candidateId = baselineCandidateId(selected);
    if (!online || !selected || !candidateId || busy) return;
    const targetError = baselinePublishTargetError(publishTarget, selected.baselineRef);
    if (targetError) {
      setError(targetError);
      return;
    }
    const ticket = listTicket.current;
    setBusy("approve");
    setError("");
    try {
      const override = publishTarget.trim() !== (selected.baselineRef ?? "").trim() ? publishTarget : undefined;
      const result = await caseApi.approveBaselineCandidate(workspace, path, candidateId, replace, override);
      if (ticket !== listTicket.current) return;
      const file = result.file || result.manifestPath || result.manifest || "";
      if (file) onSaved(file);
      await loadCandidates(candidateId);
    } catch (cause) {
      setError(baselineActionError(cause, "发布基线失败"));
    } finally {
      setBusy("");
    }
  }

  async function reject() {
    const candidateId = baselineCandidateId(selected);
    if (!online || !candidateId || busy) return;
    const ticket = listTicket.current;
    setBusy("reject");
    setError("");
    try {
      await caseApi.rejectBaselineCandidate(workspace, candidateId, path, reason);
      if (ticket !== listTicket.current) return;
      setReason("");
      await loadCandidates(candidateId);
    } catch (cause) {
      setError(baselineActionError(cause, "拒绝候选失败"));
    } finally {
      setBusy("");
    }
  }

  return {
    workspace,
    path,
    runId,
    online,
    cells,
    cellId,
    step,
    baselineKey,
    selectorKind,
    selectorValue,
    candidates,
    selected,
    selectedCell,
    publishTarget,
    replace,
    reason,
    loading,
    listing,
    busy,
    error,
    profileText: baselineProfileText(selected?.profile, selected?.profileKey),
    sourceText,
    previewPath: selected ? selected.imagePath : stepPath,
    previewCaption: selected
      ? `步骤 ${source?.step ?? "—"} · ${selected.width} × ${selected.height} px`
      : `步骤 ${Number.isInteger(stepNumber) && stepNumber > 0 ? stepNumber : "—"}`,
    cropNote: Boolean(selected?.target?.selector),
    chooseCell,
    setStep: value => {
      selectCandidate("");
      setStep(value);
    },
    setBaselineKey,
    setSelectorKind,
    setSelectorValue,
    setPublishTarget,
    setReplace,
    setReason,
    selectCandidate,
    refresh: () => {
      setError("");
      void loadCandidates();
    },
    capture: () => void capture(),
    approve: () => void approve(),
    reject: () => void reject(),
  };
}
