import { useEffect, useState } from "react";
import { Sparkles } from "lucide-react";
import { Badge, Button, Drawer, Skeleton } from "../../ui";
import { caseApi } from "./api";

const statusLabels: Record<string, string> = {
  planned: "已计划",
  running: "运行中",
  done: "已完成",
};

function pointsOf(plan: Record<string, unknown> | undefined) {
  return Array.isArray(plan?.points) ? plan!.points as Array<Record<string, unknown>> : [];
}

function taskIdOf(plan: Record<string, unknown> | undefined) {
  if (!plan) return "";
  for (const key of ["taskId", "id"]) {
    if (typeof plan[key] === "string" && plan[key]) return plan[key] as string;
  }
  if (typeof plan.path === "string") {
    const parts = plan.path.split("/").filter(Boolean);
    return parts.length >= 2 ? parts[parts.length - 2] : "";
  }
  return "";
}

export function AiTaskDrawer({
  open,
  onClose,
  workspace,
  path,
  source,
  online,
  onStarted,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  source: string;
  online: boolean;
  onStarted: () => void;
}) {
  const [instruction, setInstruction] = useState("");
  const [plan, setPlan] = useState<Record<string, unknown>>();
  const [loading, setLoading] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setInstruction("");
    setPlan(undefined);
    setError("");
    setLoading(false);
    setStarting(false);
  }, [open, path]);

  async function planTask() {
    if (!instruction.trim() || loading || !online) return;
    setLoading(true);
    setError("");
    setPlan(undefined);
    try {
      const result = await caseApi.taskPlan(
        workspace,
        `当前用例：${path}\n\n${source}\n\n修改要求：${instruction.trim()}`,
      );
      setPlan(result);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "生成计划失败");
    } finally {
      setLoading(false);
    }
  }

  const taskId = taskIdOf(plan);
  const points = pointsOf(plan);
  const needsConfirm = points.some(point =>
    Boolean(point.new) ||
    (Array.isArray(point.mocks) && point.mocks.length > 0)
  );

  async function startTask() {
    if (!taskId || starting) return;
    setStarting(true);
    setError("");
    try {
      await caseApi.taskStart(workspace, taskId, needsConfirm);
      onStarted();
      onClose();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "启动任务失败");
    } finally {
      setStarting(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="AI 修改"
      width={560}
      footer={
        <>
          <span className="case-footer-hint">{path}</span>
          <Button variant="secondary" onClick={onClose}>关闭</Button>
          {plan ? (
            <Button
              variant="primary"
              disabled={!online || !taskId || starting}
              disabledReason={!online ? "引擎未连接" : !taskId ? "计划未返回任务 ID" : undefined}
              onClick={() => void startTask()}
            >{starting ? "启动中…" : needsConfirm ? "确认并运行" : "开始任务"}</Button>
          ) : (
            <Button
              variant="primary"
              icon={<Sparkles size={16} strokeWidth={1.75} />}
              disabled={!online || !instruction.trim() || loading}
              disabledReason={!online ? "引擎未连接" : !instruction.trim() ? "先写修改要求" : undefined}
              onClick={() => void planTask()}
            >{loading ? "生成中…" : "生成计划"}</Button>
          )}
        </>
      }
    >
      <div className="case-drawer-stack">
        <label className="case-field">
          <span>修改要求</span>
          <textarea
            value={instruction}
            rows={4}
            placeholder="例如：补一条验证暂停广告隐藏的断言"
            onChange={event => setInstruction(event.target.value)}
          />
        </label>
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {loading && <Skeleton lines={6} />}
        {plan && (
          <>
            <div className="case-plan-head">
              <strong>{typeof plan.title === "string" ? plan.title : "修改计划"}</strong>
              <Badge tone={plan.status === "done" ? "ok" : plan.status === "running" ? "info" : "muted"}>
                {typeof plan.status === "string" ? statusLabels[plan.status] ?? plan.status : "已计划"}
              </Badge>
            </div>
            {needsConfirm && <p className="case-warning-text">计划包含新用例或新 Mock，运行前需要确认。</p>}
            <ol className="case-plan-points">
              {points.map((point, index) => {
                const basis = point.basis as Record<string, unknown> | null | undefined;
                const cases = Array.isArray(point.cases) ? point.cases.map(String) : [];
                return (
                  <li key={String(point.id ?? index)}>
                    <div className="case-plan-point-head">
                      <span>{typeof point.text === "string" ? point.text : `要点 ${index + 1}`}</span>
                      {point.new ? <Badge tone="info">新用例</Badge> : null}
                    </div>
                    <div className="case-plan-meta">
                      <span>{basis ? `依据：${String(basis.ref ?? basis.type ?? "已找到")}` : "依据：缺少"}</span>
                      {cases.length > 0 && <code>{cases.join(" · ")}</code>}
                    </div>
                    {Array.isArray(point.mocks) && point.mocks.length > 0 && (
                      <small>Mock：{point.mocks.map(String).join(" · ")}</small>
                    )}
                  </li>
                );
              })}
            </ol>
            {!points.length && <p className="case-muted-line">计划没有返回要点。</p>}
            <details className="case-raw-plan">
              <summary>计划原文</summary>
              <pre>{JSON.stringify(plan, null, 2)}</pre>
            </details>
          </>
        )}
      </div>
    </Drawer>
  );
}
