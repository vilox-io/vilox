import type { CaseDraft, CaseIterationChange } from "../generated/protocol";

const states = {
  unchanged: "原有条件未改变",
  additive: "仅新增条件",
  review_required: "原有条件改变，需审阅",
  unavailable: "差异无法可靠计算",
};
const categories: Record<CaseIterationChange["category"], string> = {
  input_declaration: "输入声明",
  input_value: "输入值",
  obligation: "验证义务",
  check: "检查条件",
  check_position: "检查位置／执行上下文",
  check_dependency: "检查依赖／Mock",
};
const operations = { add: "新增", modify: "修改", remove: "移除" };

export function CaseIterationDiff({ draft, dirty = false }: { draft?: CaseDraft; dirty?: boolean }) {
  const iteration = draft?.iteration;
  return <section aria-label="草稿版本与条件差异">
    {draft && <p>已保存草稿 <code>{draft.caseId}</code> · r{draft.revision}</p>}
    {dirty ? <p className="warning-text" role="status">内容尚未保存，保存后重新计算差异；下方不将旧差异视为当前编辑结果。</p> : iteration ? <>
      <p>比较基线 {iteration.baselineVersion !== undefined && <>已冻结版本 v{iteration.baselineVersion} · </>}<code>{iteration.baseline.caseId}</code> · r{iteration.baseline.revision} → 已保存 r{draft!.revision}</p>
      <p role="status">{states[iteration.state]}</p>
      {iteration.error && <p className="warning-text">差异不可用原因：{iteration.error}</p>}
      {iteration.changes.length ? <ol className="plain-list">{iteration.changes.map((change, index) => <li key={index}>
        <strong>{categories[change.category]} · {operations[change.operation]} · {change.id}{change.occurrence !== undefined ? `（第 ${change.occurrence} 次）` : ""}</strong>
        <details><summary>查看修改前／修改后</summary>
          <p>修改前</p><pre>{change.before === undefined ? "（不存在）" : JSON.stringify(change.before, null, 2)}</pre>
          <p>修改后</p><pre>{change.after === undefined ? "（不存在）" : JSON.stringify(change.after, null, 2)}</pre>
        </details>
      </li>)}</ol> : iteration.state !== "unavailable" && <p>本次比较未发现条件差异。</p>}
      <details><summary>差异诊断</summary><pre>{JSON.stringify({ baselineHash: iteration.baselineHash, candidateHash: iteration.candidateHash, changesHash: iteration.changesHash }, null, 2)}</pre></details>
    </> : draft && <p className="muted">此草稿没有 AI 迭代基线；保存不代表执行或验证通过。</p>}
  </section>;
}
