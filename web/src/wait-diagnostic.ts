const sources:Record<string,string>={native:'原生界面',ocr:'文字识别',pixels:'像素比较',visual:'视觉判断',network:'网络证据'};
const reasons:Record<string,string>={not_started:'未开始采样',matched:'条件已满足',stopped:'采样已停止',single_sample:'单次采样完成',deadline:'观察预算耗尽',failed:'采样失败',cancelled:'已取消'};
/** Historical events without the new summary remain readable. */
export function waitDiagnostic(row:{data:unknown}){
 if(!row.data||typeof row.data!=='object')return;
 const polling=(row.data as Record<string,unknown>).polling;
 if(!polling||typeof polling!=='object')return;
 const p=polling as Record<string,unknown>;
 if(p.schema!=='vilox-condition-wait-v1'||p.cadence!=='start-to-start'||typeof p.source!=='string'||!Object.hasOwn(sources,p.source)||typeof p.reason!=='string'||!Object.hasOwn(reasons,p.reason))return;
 for(const key of ['attempts','elapsedMs','samplingMs','waitingMs','intervalMs','budgetMs'])if(typeof p[key]!=='number'||!Number.isFinite(p[key])||(p[key] as number)<0)return;
 if(!Number.isInteger(p.attempts))return;
 return{source:sources[p.source]!,reason:reasons[p.reason]!,attempts:p.attempts as number,elapsedMs:p.elapsedMs as number,samplingMs:p.samplingMs as number,waitingMs:p.waitingMs as number};
}
