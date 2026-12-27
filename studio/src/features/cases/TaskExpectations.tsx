import { Badge, Input } from "../../ui";
import { taskCheckEffectiveDecision, taskCheckLocked, type DisplayPlanCheck, type TaskCheckDecision } from "./api";

interface Props {
  value: string;
  confirmed: boolean;
  disabled?: boolean;
  onChange: (value: string, confirmed: boolean) => void;
}

export function TaskExpectation({ value, confirmed, disabled, onChange }: Props) {
  return (
    <div className="case-task-expectation">
      <label className="case-field">
        <span>预期结果</span>
        <Input
          size="sm"
          placeholder="描述操作后应看到的结果"
          disabled={disabled}
          value={value}
          onChange={event => onChange(event.target.value, false)}
        />
      </label>
      <label>
        <input
          type="checkbox"
          disabled={disabled || !value.trim()}
          checked={confirmed}
          onChange={event => onChange(value, event.target.checked)}
        />
        已核对预期结果
      </label>
    </div>
  );
}

export const taskCheckConditionLabels: Record<string, string> = {
  text: "文本",
  inputValue: "输入值",
  checked: "选中状态",
  visual: "视觉",
};

function taskCheckExpectedPlaceholder(condition: string) {
  if (condition === "inputValue") return "预期输入值，包括空字符串";
  if (condition === "visual") return "描述整屏画面应满足的预期";
  return "预期值";
}

export function taskCheckExpectedText(condition: string, expected: unknown): string {
  if (condition === "checked") {
    if (expected === true) return "选中";
    if (expected === false) return "未选中";
    return String(expected ?? "");
  }
  if (typeof expected === "string") return expected;
  return String(expected ?? "");
}

function shortRef(value: string) {
  return value.length > 16 ? `${value.slice(0, 7)}…${value.slice(-5)}` : value;
}

// Renders the model-suggested check candidates of one plan point. They are
// candidates only: nothing executes unless the author explicitly accepts an
// item, and an explicit reject keeps it out of generated assertions. Accepting
// also allows editing the expectation text or checked state; the observation,
// node binding and condition always stay the reviewed server-side facts.
// inputValue binds only public editable nodes — protected controls never
// enter the exploration evidence a candidate can reference — and visual
// checks carry an independent full-screen expectation with no node target.
export function TaskPlanChecksReview({
  checks,
  decisions,
  disabled,
  onDecision,
  onEditExpected,
}: {
  checks: DisplayPlanCheck[];
  decisions: Record<string, TaskCheckDecision>;
  disabled?: boolean;
  onDecision: (checkId: string, accepted: boolean) => void;
  onEditExpected: (checkId: string, expected: string | boolean | undefined) => void;
}) {
  if (!checks.length) return null;
  return (
    <div className="case-task-expectation">
      <div className="case-plan-head">
        <strong>模型建议检查</strong>
        <Badge tone="muted">{checks.every(taskCheckLocked) ? "已裁定" : "候选 · 未确认不执行"}</Badge>
      </div>
      <p className="case-muted-line">
        逐项决定后才能启动任务。首次接受时可以修改预期值。已保存的决定和预期已锁定，需要修改时请重新规划。
      </p>
      {checks.map((check, index) => {
        const checkId = check.checkId;
        const accepted = taskCheckEffectiveDecision(check, decisions[checkId]);
        const locked = taskCheckLocked(check);
        const readOnly = disabled || locked;
        const editedExpected = locked ? check.expected : decisions[checkId]?.expected;
        const condition: string = typeof check.condition === "string" ? check.condition : "text";
        const radioName = `task-check-${checkId}`;
        const reviewName = `task-check-review-${checkId}`;
        return (
          <div key={checkId || index} className="case-device-option" style={{ flexDirection: "column", alignItems: "stretch", gap: 6, cursor: "default" }}>
            <div className="case-plan-point-head">
              <span>{taskCheckConditionLabels[condition] ?? condition}检查</span>
              <Badge tone={accepted === true ? "ok" : accepted === false ? "muted" : "warn"}>
                {accepted === true ? "已接受" : accepted === false ? "已拒绝" : "待决定"}
              </Badge>
            </div>
            <div className="case-plan-meta" style={{ overflowWrap: "anywhere" }}>
              <span>观察 {shortRef(check.observationId)}</span>
              {condition !== "visual" && typeof check.nodeRef === "number" && (
                <span>节点 #{check.nodeRef}</span>
              )}
              {condition === "visual" && <span>整屏画面</span>}
            </div>
            {condition === "visual" && (
              <small className="case-muted-line" style={{ overflowWrap: "anywhere" }}>
                视觉检查由模型审阅运行时的当前画面；模型不可用或证据不足时该项未验证，不算通过。
              </small>
            )}
            {accepted !== true && (
              <small className="case-muted-line" style={{ overflowWrap: "anywhere" }}>
                预期：{check.expected === undefined ? "接受时填写" : taskCheckExpectedText(condition, check.expected)}
              </small>
            )}
            {condition === "inputValue" && (
              <small className="case-muted-line" style={{ overflowWrap: "anywhere" }}>
                输入值检查的计划不预填预期；接受后必须明确输入期望值，需要空值时勾选「预期为空」。
              </small>
            )}
            {accepted === true && condition !== "checked" && (
              <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                <Input
                  size="sm"
                  value={editedExpected !== undefined ? String(editedExpected) : String(check.expected ?? "")}
                  disabled={readOnly || editedExpected === ""}
                  placeholder={taskCheckExpectedPlaceholder(condition)}
                  aria-label={`候选检查 ${index + 1} 的预期值`}
                  autoComplete="off"
                  style={{ flex: 1, minWidth: 0 }}
                  onChange={event => {
                    // Clearing the box must not read as an explicit empty
                    // expectation: that assertion only exists through the
                    // 「预期为空」toggle, otherwise the candidate falls back to
                    // its plan-time value (or stays unfilled for inputValue).
                    const value = event.target.value;
                    onEditExpected(checkId, value === "" ? undefined : value);
                  }}
                />
                {condition !== "visual" && (
                  <label style={{ display: "flex", alignItems: "center", gap: 6, whiteSpace: "nowrap" }}>
                    <input
                      type="checkbox"
                      disabled={readOnly}
                      checked={editedExpected === ""}
                      aria-label={`候选检查 ${index + 1} 的预期为空`}
                      onChange={event => onEditExpected(checkId, event.target.checked ? "" : undefined)}
                    />
                    <span>预期为空</span>
                  </label>
                )}
              </div>
            )}
            {accepted === true && condition === "checked" && (
              <div
                role="radiogroup"
                aria-label={`候选检查 ${index + 1} 的勾选预期`}
                style={{ display: "flex", alignItems: "center", gap: 16 }}
              >
                <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                  <input
                    type="radio"
                    name={reviewName}
                    disabled={readOnly}
                    checked={(editedExpected !== undefined ? editedExpected : check.expected) === true}
                    onChange={() => onEditExpected(checkId, true)}
                  />
                  <span>选中</span>
                </label>
                <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                  <input
                    type="radio"
                    name={reviewName}
                    disabled={readOnly}
                    checked={(editedExpected !== undefined ? editedExpected : check.expected) === false}
                    onChange={() => onEditExpected(checkId, false)}
                  />
                  <span>未选中</span>
                </label>
              </div>
            )}
            <div
              role="radiogroup"
              aria-label={`候选检查 ${index + 1} 的决定`}
              style={{ display: "flex", alignItems: "center", gap: 16 }}
            >
              <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                <input
                  type="radio"
                  name={radioName}
                  disabled={readOnly}
                  checked={accepted === true}
                  onChange={() => onDecision(checkId, true)}
                />
                <span>接受</span>
              </label>
              <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
                <input
                  type="radio"
                  name={radioName}
                  disabled={readOnly}
                  checked={accepted === false}
                  onChange={() => onDecision(checkId, false)}
                />
                <span>拒绝</span>
              </label>
            </div>
          </div>
        );
      })}
    </div>
  );
}
