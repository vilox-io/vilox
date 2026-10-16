/** Human guidance follows the typed receipt, never exception-message matching. */
export function agentDiagnostic(row:{type:string;data:unknown}){
 if(row.type!=='agent_terminal')return;
 const value=(row.data as {terminal?:{reason?:unknown;outcomeUnknown?:unknown}})?.terminal;
 if(typeof value?.reason!=='string')return;
 const reasons:Record<string,string>={done:'Agent 动作阶段完成',prerequisite:'执行前提未满足',model_blocked:'Agent 需要补充条件',checkpoint_unproved:'中间检查未通过',decision_budget:'决策次数已用尽',model_budget:'模型调用次数已用尽',action_budget:'操作次数已用尽',rejected_limit:'连续操作被拒绝',no_progress:'重复操作没有可证实的进展',action_unknown:'操作结果未知',cancelled:'执行已取消',deadline:'执行时间已用尽',execution_failed:'执行失败'};
 return{reason:reasons[value.reason]??'Agent 已停止',guidance:value.outcomeUnknown?'保留原会话，先核对执行与清理记录，不要重复操作。':'查看本次报告中的前提、独立检查与执行记录，再决定下一步。'};
}
