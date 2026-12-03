import { useState } from "react";
import {
  Braces,
  CircleDot,
  Crosshair,
  GripVertical,
  Plus,
  Trash2,
} from "lucide-react";
import { Button, EmptyState } from "../../ui";
import { newStep, selectorFromTarget, selectorOperations, selectorValue, stepDetail, stepTarget, type StepDraft } from "./steps";

function indexed(steps: StepDraft[]) {
  return steps.map((step, index) => step.index === index ? step : { ...step, index });
}

export function StepsView({
  steps,
  editable,
  onChange,
  onPickSelector,
  onRecordFrom,
}: {
  steps: StepDraft[];
  editable: boolean;
  onChange: (steps: StepDraft[]) => void;
  onPickSelector: (index: number) => void;
  onRecordFrom: (index: number) => void;
}) {
  const [dragIndex, setDragIndex] = useState<number | null>(null);
  const [overIndex, setOverIndex] = useState<number | null>(null);
  const [paramsFor, setParamsFor] = useState<string | null>(null);
  const [paramsText, setParamsText] = useState("");
  const [paramsError, setParamsError] = useState("");

  function replace(index: number, patch: Partial<StepDraft>) {
    onChange(indexed(steps.map((step, position) => position === index ? { ...step, ...patch } : step)));
  }

  function remove(index: number) {
    if (paramsFor === steps[index].id) closeParams();
    onChange(indexed(steps.filter((_, position) => position !== index)));
  }

  function insert(index: number) {
    onChange(indexed([...steps.slice(0, index), newStep(index), ...steps.slice(index)]));
  }

  function drop(index: number) {
    if (dragIndex === null || dragIndex === index) {
      setDragIndex(null);
      setOverIndex(null);
      return;
    }
    const next = [...steps];
    const [moved] = next.splice(dragIndex, 1);
    next.splice(index, 0, moved);
    onChange(indexed(next));
    setDragIndex(null);
    setOverIndex(null);
  }

  function editParams(step: StepDraft) {
    setParamsFor(step.id);
    setParamsText(JSON.stringify(step.params, null, 2));
    setParamsError("");
  }

  function closeParams() {
    setParamsFor(null);
    setParamsText("");
    setParamsError("");
  }

  function saveParams(step: StepDraft) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(paramsText);
    } catch {
      setParamsError("参数必须是合法的 JSON 对象。");
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setParamsError("参数必须是 JSON 对象。");
      return;
    }
    const params = parsed as Record<string, unknown>;
    const selector = selectorValue(params);
    replace(steps.indexOf(step), {
      params,
      ...(selectorOperations(step.operation)
        ? { target: stepTarget({ target: "", params }) }
        : step.operation === "key" && typeof params.key === "string"
          ? { target: params.key }
          : {}),
    });
    closeParams();
  }

  if (!steps.length) {
    return (
      <EmptyState
        icon={<Crosshair size={32} strokeWidth={1.75} />}
        title="还没有步骤"
        description={editable ? "插入一个步骤，或从代码视图开始编辑。" : "这个用例没有可显示的线性步骤。"}
        action={editable ? <Button size="sm" variant="secondary" onClick={() => insert(0)}>插入步骤</Button> : undefined}
      />
    );
  }

  return (
    <div className="case-steps">
      <div className="case-steps-head" aria-hidden="true">
        <span className="case-step-grip" />
        <span className="case-step-index">#</span>
        <span className="case-step-action">操作</span>
        <span className="case-step-target">目标</span>
        <span className="case-step-tools" />
      </div>
      <ol className="case-step-list">
        {steps.map((step, index) => (
          <li
            key={step.id}
            className={
              "case-step" +
              (overIndex === index ? " is-over" : "") +
              (dragIndex === index ? " is-dragging" : "")
            }
            onDragOver={event => {
              if (dragIndex === null) return;
              event.preventDefault();
              setOverIndex(index);
            }}
            onDragLeave={() => setOverIndex(current => current === index ? null : current)}
            onDrop={event => {
              event.preventDefault();
              drop(index);
            }}
          >
            <span
              className="case-step-grip"
              draggable={editable}
              title={editable ? "拖动排序" : undefined}
              aria-label={editable ? `拖动第 ${index + 1} 步` : undefined}
              role={editable ? "button" : undefined}
              onDragStart={event => {
                if (!editable) return;
                setDragIndex(index);
                event.dataTransfer.effectAllowed = "move";
              }}
              onDragEnd={() => {
                setDragIndex(null);
                setOverIndex(null);
              }}
            >
              {editable && <GripVertical size={16} strokeWidth={1.75} />}
            </span>
            <span className="case-step-index">{index + 1}</span>
            {editable ? (
              <>
                <input
                  className="case-step-action-input"
                  value={step.operation}
                  aria-label={`第 ${index + 1} 步操作`}
                  onChange={event => replace(index, { operation: event.target.value })}
                />
                <input
                  className="case-step-target-input"
                  value={step.target}
                  aria-label={`第 ${index + 1} 步目标`}
                  placeholder="选择器值或 {…}"
                  readOnly={!selectorOperations(step.operation)}
                  onChange={event => {
                    const target = event.target.value;
                    const params = { ...step.params };
                    const selector = selectorFromTarget(step, target);
                    if (selector) params.selector = selector;
                    else delete params.selector;
                    replace(index, { target, params });
                  }}
                />
                <span className="case-step-tools">
                  <button type="button" className="case-icon-button" title="编辑参数" aria-label="编辑参数" onClick={() => editParams(step)}>
                    <Braces size={16} strokeWidth={1.75} />
                  </button>
                  {selectorOperations(step.operation) && (
                    <button type="button" className="case-icon-button" title="换选择器" aria-label="换选择器" onClick={() => onPickSelector(index)}>
                      <Crosshair size={16} strokeWidth={1.75} />
                    </button>
                  )}
                  <button type="button" className="case-icon-button" title="从这一步补录" aria-label="从这一步补录" onClick={() => onRecordFrom(index)}>
                    <CircleDot size={16} strokeWidth={1.75} />
                  </button>
                  <button type="button" className="case-icon-button" title="在此后插入" aria-label="在此后插入" onClick={() => insert(index + 1)}>
                    <Plus size={16} strokeWidth={1.75} />
                  </button>
                  <button type="button" className="case-icon-button is-danger" title="删除步骤" aria-label="删除步骤" onClick={() => remove(index)}>
                    <Trash2 size={16} strokeWidth={1.75} />
                  </button>
                </span>
              </>
            ) : (
              <>
                <code className="case-step-action-text">{step.operation || "—"}</code>
                <code className="case-step-target-text">{step.target || "—"}</code>
                <span className="case-step-tools" />
              </>
            )}
            {stepDetail(step) && paramsFor !== step.id && <pre className="case-step-detail">{stepDetail(step)}</pre>}
            {editable && paramsFor === step.id && (
              <div className="case-step-params-editor">
                <textarea
                  value={paramsText}
                  rows={6}
                  aria-label={`第 ${index + 1} 步参数 JSON`}
                  onChange={event => {
                    setParamsText(event.target.value);
                    setParamsError("");
                  }}
                />
                {paramsError && <p className="case-error-text" role="alert">{paramsError}</p>}
                <div className="case-step-params-actions">
                  <Button size="sm" variant="secondary" onClick={closeParams}>取消</Button>
                  <Button size="sm" variant="secondary" onClick={() => saveParams(step)}>保存参数</Button>
                </div>
              </div>
            )}
          </li>
        ))}
      </ol>
      {editable && (
        <div className="case-step-add">
          <Button size="sm" variant="ghost" icon={<Plus size={16} strokeWidth={1.75} />} onClick={() => insert(steps.length)}>插入步骤</Button>
        </div>
      )}
    </div>
  );
}
