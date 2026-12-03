import type { Device, GoalView } from "../generated/protocol";
import { json } from "../components/ui";
import { deviceLabel } from "../device-state";

const operations: Record<string, string> = { tap: "点击", type: "输入", scroll: "容器滚动", key: "按键", wait: "等待条件", vision: "视觉定位与点击" };
export function GoalTrace({ goals, devices = [], attemptId }: { goals: readonly GoalView[]; devices?: readonly Device[]; attemptId?: string }) {
  const selected = attemptId ? goals.filter(goal => goal.attemptId === attemptId) : goals;
  if (!selected.length) return null;
  return <section className="panel">
    <h3>目标执行过程</h3>
    <p className="muted">目标完成和 AI 探索结束不代表测试通过；结论来自已执行的业务检查。</p>
    {selected.map(goal => <details key={`${goal.attemptId}:${goal.operationId}`} open={goal.state === "running"}>
      <summary>{deviceLabel(devices.find(device => device.deviceId === goal.deviceId), goal.deviceId)} · {goal.goal} · {goal.state === "running" ? "执行中" : goal.state === "interrupted" ? "执行已中断" :
        goal.result?.status === "completed" ? "目标条件已满足" : goal.result?.status === "explored" ? "AI 探索结束，待业务验证" : "未完成"}</summary>
      {goal.result?.code && <p role="status">{goal.result.stage} · {goal.result.code}</p>}
      <p className="muted">{goal.decisionSource === "host" ? "宿主决策" : "配置的决策模型"}{goal.pending ? " · 等待宿主选择" : ""}</p>
      <ol>{goal.steps.map(step => <li key={step.operationId}>
        <strong>{operations[step.operation] ?? step.operation}</strong> · {step.modelRequired ? "复跑需要模型" : "确定性操作"}
        <pre>{json(step.params)}</pre>
        <small>实际输入 {step.inputRefs.length} 次 · 观察 {step.observationId}</small>
      </li>)}</ol>
    </details>)}
  </section>;
}
