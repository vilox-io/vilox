import type {Check,RunEvent,NetworkFlow} from './contracts.js';
export function checkWindow(check:Check,startedAt:string,events:RunEvent[],now=Date.now()){
 if(!check.window)return;
 const anchor=check.window.afterAction?events.filter(e=>e.type==='action'&&(e.data as any)?.status==='dispatched'&&!['wait','observe'].includes((e.data as any)?.action?.type)).at(-1):check.window.afterCheckId?events.filter(e=>e.type==='check'&&(e.data as any)?.checkId===check.window!.afterCheckId).at(-1):undefined;
 if(check.window.afterAction&&!anchor)throw Error('观察窗口尚无已派发的动作起点');
 if(check.window.afterCheckId&&(!anchor||(anchor.data as any)?.verdict!=='passed'))throw Error('观察窗口的前置检查尚未通过');
 const start=Date.parse((anchor?.data as any)?.observedAt??anchor?.at??startedAt);if(!Number.isFinite(start)||start>now)throw Error('观察窗口缺少有效起点');
 return{start,end:now,elapsedMs:now-start,remainingMs:Math.max(0,check.window.minDurationMs-(now-start)),anchorId:anchor?.id};
}
export function windowFlows(flows:NetworkFlow[],start:number){return flows.filter(f=>{const at=Date.parse(f.startedAt);if(!Number.isFinite(at))throw Error('请求缺少有效时间，不能作时序判定');return at>=start;});}
