import {setTimeout as pause} from 'node:timers/promises';
import {z} from 'zod';
import {ActionRejectedError} from '@vilox/device/integration';

const ms=z.number().finite().nonnegative();
export const ConditionWaitSummarySchema=z.object({
 schema:z.literal('vilox-condition-wait-v1'),source:z.enum(['native','ocr','pixels','visual','network']),
 reason:z.enum(['not_started','matched','stopped','single_sample','deadline','failed','cancelled']),
 cadence:z.literal('start-to-start'),intervalMs:ms,budgetMs:ms,attempts:z.number().int().nonnegative(),
 elapsedMs:ms,samplingMs:ms,waitingMs:ms,
}).strict().superRefine((value,ctx)=>{
 if(value.samplingMs+value.waitingMs>value.elapsedMs+.001)ctx.addIssue({code:'custom',message:'Condition work exceeds its recorded elapsed time'});
 if(['matched','stopped','single_sample'].includes(value.reason)&&value.attempts===0||value.reason==='not_started'&&value.attempts!==0)ctx.addIssue({code:'custom',message:'Condition completion differs from its attempted samples'});
});
export type ConditionWaitSummary=z.infer<typeof ConditionWaitSummarySchema>;
export interface ConditionDeadline {
 readonly deadline:number;readonly budgetMs:number;readonly elapsedMs:number;readonly remainingMs:number;readonly expired:boolean;
 accepts():boolean;
}
export type ConditionDecision<T>={state:'matched'|'pending'|'stop';value:T};
export interface ConditionWaitResult<T> {
 reason:'matched'|'stopped'|'single_sample'|'deadline';value?:T;lastTimely?:T;summary:ConditionWaitSummary;
}

/** A sampling failure that keeps the exact timing/evidence summary available to
 * the caller.  The original source error remains the cause; callers must not
 * infer a device or business verdict from the summary alone. */
const conditionSummaryKey=Symbol('vilox.conditionWaitSummary');
export type ConditionWaitFailure=Error & {[conditionSummaryKey]?:ConditionWaitSummary};
/** Read the timing summary attached to a source failure without changing its
 * identity or error code. This lets existing failure/cleanup classifiers keep
 * their original cause while reports can still expose sampling diagnostics. */
export function conditionWaitSummary(error:unknown):ConditionWaitSummary|undefined{
 return error&&typeof error==='object'?(error as ConditionWaitFailure)[conditionSummaryKey]:undefined;
}
function retainConditionSummary(error:unknown,summary:ConditionWaitSummary){
 if(!error||typeof error!=='object')return;
 try{Object.defineProperty(error,conditionSummaryKey,{configurable:true,enumerable:false,value:summary,writable:false});}catch{/* frozen third-party errors still retain wait.summary() */}
}

/** Shared condition sampling policy. Adapters retain evidence semantics, source
 * errors and native ownership. No input replay, implicit fallback or cleanup is
 * performed here. Existing target readers may reveal a target through their
 * guarded action path; this coordinator has no Driver or dispatch authority.
 * An admitted sample settles before cancellation is returned. */
export class ConditionWait {
 private attempts=0;
 private samplingMs=0;
 private waitingMs=0;
 private used=false;
 private reason:ConditionWaitSummary['reason']='not_started';
 private finishedAt?:number;
 constructor(readonly budget:ConditionDeadline,private readonly options:{
  source:ConditionWaitSummary['source'];intervalMs:number;once?:boolean;signal?:AbortSignal;cancelled?:()=>boolean;
 },private readonly sleep:(milliseconds:number,signal?:AbortSignal)=>Promise<void>=async(milliseconds,signal)=>{await pause(milliseconds,undefined,{signal});}){
  if(!Number.isFinite(options.intervalMs)||options.intervalMs<0||!Number.isFinite(budget.budgetMs)||budget.budgetMs<0||!Number.isFinite(budget.deadline))throw new ActionRejectedError('Condition sampling requires a bounded budget and finite interval');
 }
 private checkCancellation(){
  this.options.signal?.throwIfAborted();
  if(this.options.cancelled?.())throw new ActionRejectedError('Execution cancelled');
 }
 summary():ConditionWaitSummary{
  return{schema:'vilox-condition-wait-v1',source:this.options.source,reason:this.reason,cadence:'start-to-start',intervalMs:this.options.intervalMs,budgetMs:this.budget.budgetMs,attempts:this.attempts,elapsedMs:this.finishedAt??this.budget.elapsedMs,samplingMs:this.samplingMs,waitingMs:this.waitingMs};
 }
 async run<T>(sample:(attempt:{index:number;deadline:number})=>Promise<ConditionDecision<T>>):Promise<ConditionWaitResult<T>>{
  if(this.used)throw new ActionRejectedError('A condition wait cannot be restarted');this.used=true;
  let value:T|undefined,lastTimely:T|undefined;
  const finish=(reason:ConditionWaitResult<T>['reason']):ConditionWaitResult<T>=>{this.reason=reason;this.finishedAt=this.budget.elapsedMs;return{reason,value,lastTimely,summary:this.summary()};};
  try{
   while(true){
    this.checkCancellation();if(this.budget.expired)return finish('deadline');
    const started=this.budget.elapsedMs;let decision:ConditionDecision<T>;
    try{decision=await sample({index:++this.attempts,deadline:this.budget.deadline});}
    finally{this.samplingMs+=Math.max(0,this.budget.elapsedMs-started);}
    this.checkCancellation();value=decision.value;
    if(this.budget.expired||!this.budget.accepts())return finish('deadline');
    lastTimely=value;
    if(decision.state==='matched')return finish('matched');
    if(decision.state==='stop')return finish('stopped');
    if(this.options.once)return finish('single_sample');
    if(this.budget.expired)return finish('deadline');
    // Acquisition and evaluation already consumed part (or all) of the period.
    // Never add a full sleep after a slow capture, OCR or model response.
    const delay=Math.min(Math.max(0,this.options.intervalMs-(this.budget.elapsedMs-started)),this.budget.remainingMs);
    if(delay>0){const waiting=this.budget.elapsedMs;try{await this.sleep(delay,this.options.signal);}finally{this.waitingMs+=Math.max(0,this.budget.elapsedMs-waiting);}}
   }
  }catch(error){this.reason=this.options.signal?.aborted||this.options.cancelled?.()?'cancelled':'failed';this.finishedAt=this.budget.elapsedMs;retainConditionSummary(error,this.summary());throw error;}
 }
}
