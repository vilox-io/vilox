/** Describe the recorded replay event; a cache miss does not prove fingerprint
 * drift, and neither a miss nor stale replay proves that a model ran afterward. */
export function replayDiagnostic(row:{type:string;data:unknown}){
 if(row.type!=='agent_replay_miss'&&row.type!=='agent_replay_stale')return undefined;
 const payload=row.data&&typeof row.data==='object'&&!Array.isArray(row.data)?row.data as Record<string,unknown>:{};
 const text=(key:string)=>typeof payload[key]==='string'?payload[key] as string:undefined;
 const reason=text('reason'),changed=reason==='start_observation_changed'||reason==='pre-action observation changed'||reason==='post-action observation changed';
 const detail={reason,error:text('error'),traceId:text('traceId'),environmentHash:text('environmentHash')};
 if(changed)return{...detail,kind:'changed',label:'界面变化',title:'回放观察已变化',summary:'当前观察与保存的回放记录不一致。执行结果以后续动作与断言为准。'};
 if(reason==='no_record')return{...detail,kind:'miss',label:'无回放记录',title:'尚无回放记录',summary:'这项任务尚无可用的回放记录。这是缓存状态，执行结果以实际断言为准。'};
 if(reason==='environment_changed')return{...detail,kind:'miss',label:'环境变化',title:'回放环境已变化',summary:'运行环境与保存记录不一致，原记录无法复用。执行结果以后续事件为准。'};
 if(row.type==='agent_replay_stale')return{...detail,kind:'stale',label:'回放中断',title:'原回放未能继续',summary:'原回放未能完成，具体原因见下方记录。是否重新调用模型以实际模型事件为准。'};
 return{...detail,kind:'miss',label:'回放未命中',title:'回放记录不可用',summary:'当前没有可复用的回放记录，具体原因见下方记录。严格回放不会自动改为模型执行。'};
}
