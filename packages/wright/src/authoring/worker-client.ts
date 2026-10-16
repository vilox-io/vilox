import type {ChildProcess} from 'node:child_process';
import type {DeviceOwnership,OwnedNativeProcess} from '@vilox/device/integration';
import {startCodeProcess} from './code-process.js';
import {AgentToolDescriptorsSchema,CodeExecutionError,type TestRuntime} from '../execution.js';
import type {TestBundle} from './bundle.js';
import type {RunSelection} from './runner.js';
import {ScreenshotAssertionSchema} from '../screenshot.js';
import {ScreenTextReadRequestSchema,ScreenTextLocateRequestSchema,ScreenTextInputSchema,ScreenTextResultSchema,GroundedScreenTextTargetSchema} from '../screen-text.js';
import {ScreenTextConditionsRequestSchema,ScreenTextConditionsResultSchema} from '../screen-text-conditions.js';
import {ObservationSessionRequestSchema,ObservationSessionResultSchema} from '../observation-session.js';
import {canonical} from '../identity.js';

export interface WorkerRequest {
  mode:'collect'|'session';workerInfo?:{workerId:string;target:string};bundle?:TestBundle;config:string;selection:RunSelection;
  teardownTimeoutMs?:number;variables?:Record<string,string>;
}
/** Collection is bounded and never receives a device execution port. */
export function collectWorker<T>(request:Pick<WorkerRequest,'config'|'selection'>,timeoutMs:number,signal?:AbortSignal):Promise<T>{
 return new Promise((resolve,reject)=>{
  let owned:OwnedNativeProcess|undefined,settled=false;
  const finish=(error?:Error,value?:T)=>{if(settled)return;settled=true;clearTimeout(timer);signal?.removeEventListener('abort',cancel);void starting.then(()=>owned?.stop()).then(()=>error?reject(error):resolve(value!),reject);};
  const cancel=()=>finish(new Error('Test collection cancelled'));
  const timer=setTimeout(()=>finish(new Error('Test collection exceeded its time budget')),timeoutMs);
  const starting=startCodeProcess({...request,mode:'collect'}).then(process=>{
   owned=process.owned;process.child.stdout!.resume();process.child.stderr!.resume();
   process.child.on('error',error=>finish(error));process.child.on('exit',code=>{if(!settled)finish(new Error(`Collection process exited without a result (${code})`));});
   process.child.on('message',(message:any)=>{if(message.type==='complete')finish(undefined,message.value);else if(message.type==='failed')finish(new CodeExecutionError(message.error,message.cleanup??'unknown',message.code));else finish(new Error('Collection attempted a runtime operation'));});
   if(!settled)process.start();
  });
  void starting.catch(error=>{if(!settled){settled=true;clearTimeout(timer);signal?.removeEventListener('abort',cancel);reject(error);}});
  signal?.addEventListener('abort',cancel,{once:true});if(signal?.aborted)cancel();
 });
}

/** One isolated code worker per target attempt, with sequential test epochs. */
export class CodeWorker {
 private worker?:ChildProcess;private native?:OwnedNativeProcess;private readonly starting:Promise<void>;
 private readonly ready:Promise<void>;private readyResolve!:()=>void;private readyReject!:(error:Error)=>void;
 private active?:{id:number;runtime:TestRuntime;resolve:()=>void;reject:(error:Error)=>void;dispose:()=>void};
 private sequence=0;private dead=false;private closing?:Promise<void>;
 private toolSequence=0;
 private readonly toolCalls=new Map<number,{runtime:TestRuntime;revoked:boolean;resolve:(value:unknown)=>void;reject:(error:Error)=>void;dispose:()=>void}>();
 private closeResolve?:()=>void;private closeReject?:(error:Error)=>void;
 private readonly output={stdout:[] as Buffer[],stderr:[] as Buffer[]};private readonly sizes={stdout:0,stderr:0};private readonly truncated={stdout:false,stderr:false};
 constructor(private readonly request:Omit<WorkerRequest,'mode'>,ownership?:DeviceOwnership){
  this.ready=new Promise((resolve,reject)=>{this.readyResolve=resolve;this.readyReject=reject;});void this.ready.catch(()=>{});
  const owned=ownership?{...ownership,retainProcess:async(reference:string,cleanup:()=>Promise<void>)=>ownership.retainProcess?.(reference,async()=>{await this.close();await cleanup();})}:undefined;
  this.starting=startCodeProcess({...request,mode:'session'},owned).then(process=>{
   this.worker=process.child;this.native=process.owned;
   for(const channel of ['stdout','stderr'] as const)this.worker[channel]!.on('data',(chunk:Buffer)=>{const bytes=Buffer.from(chunk),room=65536-this.sizes[channel];if(bytes.length>room)this.truncated[channel]=true;if(room>0){this.output[channel].push(bytes.subarray(0,room));this.sizes[channel]+=Math.min(room,bytes.length);}});
   this.worker.on('error',error=>this.crashed(error));
   this.worker.on('exit',code=>{if(!this.dead)this.crashed(new Error(`Code process exited unexpectedly (${code})`));});
   this.worker.on('message',message=>{void this.message(message).catch(error=>this.crashed(error));});process.start();
  });void this.starting.catch(error=>this.crashed(error));
 }
 private post(message:Record<string,any>){void this.starting.then(()=>{if(this.worker?.connected)this.worker.send!(message);}).catch(error=>this.crashed(error));}
 private async terminate(){await this.starting.catch(()=>{});await this.native?.stop();}

 private invokeTool(active:NonNullable<CodeWorker['active']>,registrationId:number,name:string,input:unknown,runtime:TestRuntime){
  if(this.active!==active||runtime.signal.aborted||!Number.isSafeInteger(registrationId))return Promise.reject(new Error('Agent tool owner is no longer active'));
  return new Promise<unknown>((resolve,reject)=>{
   const toolCallId=++this.toolSequence;
   const cancel=()=>{const call=this.toolCalls.get(toolCallId);if(call)call.revoked=true;reject(new Error('Agent tool cancelled'));};
   this.toolCalls.set(toolCallId,{runtime,revoked:false,resolve,reject,dispose:()=>runtime.signal.removeEventListener('abort',cancel)});
   runtime.signal.addEventListener('abort',cancel,{once:true});
   this.post({type:'invoke-tool',requestId:active.id,toolCallId,registrationId,name,input});
  });
 }
 private endTools(error:Error){for(const call of this.toolCalls.values()){call.dispose();call.reject(error);}this.toolCalls.clear();}

 get reusable(){return!this.dead&&!this.closing;}
 private crashed(error:Error){
  if(this.dead)return;this.dead=true;this.endTools(error);this.readyReject(error);this.closeReject?.(error);const active=this.active;this.active=undefined;active?.dispose();
  const code=(error as {code?:string}).code;
  void this.terminate().then(()=>this.flush(active?.runtime)).then(()=>active?.reject(error instanceof CodeExecutionError?error:new CodeExecutionError(error.message,'unknown',code)),cleanup=>active?.reject(new CodeExecutionError(error.message+'; process cleanup/log capture: '+String(cleanup),'unknown',code)));
 }
 private async flush(runtime?:TestRuntime){
  await new Promise(resolve=>setImmediate(resolve));
  for(const channel of ['stdout','stderr'] as const){let body=Buffer.concat(this.output[channel]).toString('utf8');if(this.truncated[channel])body=body.slice(0,Math.max(0,body.lastIndexOf('\n')+1))+'[output truncated]\n';this.output[channel]=[];this.sizes[channel]=0;this.truncated[channel]=false;if(body&&runtime?.attach)await runtime.attach(channel,{contentType:'text/plain',body});}
 }
 private async message(message:any){
  if(message.type==='ready'){this.readyResolve();return;}
  if(message.type==='closed'){this.closeResolve?.();return;}
  if(message.type==='close-failed'){this.closeReject?.(new CodeExecutionError(message.error,message.cleanup??'unknown',message.code));return;}
  if(message.type==='failed'&&message.requestId===undefined){this.crashed(new CodeExecutionError(message.error,message.cleanup??'unknown',message.code));return;}
  const active=this.active;if(!active||message.requestId!==undefined&&message.requestId!==active.id)return;
  if(message.type==='tool-result'){
   const call=this.toolCalls.get(message.toolCallId);if(!call)return;this.toolCalls.delete(message.toolCallId);call.dispose();
   if(message.error)call.reject(Object.assign(new Error(message.error.message),{code:message.error.code}));else call.resolve(message.value);return;
  }
  if(message.type==='complete'||message.type==='failed'){
   this.endTools(new Error('Code worker test epoch has ended'));
   active.dispose();await this.flush(active.runtime);this.active=undefined;
   if(message.type==='failed'){this.dead=true;await this.terminate();active.reject(new CodeExecutionError(message.error,['complete','failed'].includes(message.cleanup)?message.cleanup:'unknown',message.code));}else active.resolve();return;
  }
  if(message.type!=='operation')return;
  try{
   const tool=message.toolCallId===undefined?undefined:this.toolCalls.get(message.toolCallId);
   const audit=['attach','event'].includes(message.method)||message.method==='registeredActionEvent'&&message.input?.phase!=='started';
   let value:unknown;const runtime=message.toolCallId===undefined?active.runtime:tool?.runtime;
   if(!runtime)throw new Error('Agent tool invocation has ended');
   if(tool?.revoked&&!audit)throw new Error('Agent tool cancelled; only final audit may be written');
   if(message.method==='action')value=await runtime.action(message.title,message.input,message.tools===undefined?undefined:{definitions:AgentToolDescriptorsSchema.parse(message.tools),invoke:(name,input,ports)=>this.invokeTool(active,message.registrationId,name,input,ports)});
   else if(message.method==='check')value=await runtime.check(message.input.check,message.input.options);
   else if(message.method==='assertValue'&&runtime.assertValue)value=await runtime.assertValue(message.input);
   else if(message.method==='observe')value=await runtime.observe(message.input);
   else if(message.method==='snapshot'&&runtime.snapshot){const request=ObservationSessionRequestSchema.parse(message.input),result=ObservationSessionResultSchema.parse(await runtime.snapshot(request));if(canonical(result.request)!==canonical(request))throw new Error('Observation session response differs from its frozen request');value=result;}
   else if(message.method==='query'&&runtime.query)value=await runtime.query(message.input);
   else if(message.method==='locate'&&runtime.locate)value=await runtime.locate(message.input);
   else if(message.method==='screenText'&&runtime.screenText)value=ScreenTextResultSchema.parse(await runtime.screenText(ScreenTextReadRequestSchema.parse(message.input)));
   else if(message.method==='screenTextConditions'&&runtime.screenTextConditions)value=ScreenTextConditionsResultSchema.parse(await runtime.screenTextConditions(ScreenTextConditionsRequestSchema.parse(message.input)));
   else if(message.method==='locateScreenText'&&runtime.locateScreenText)value=GroundedScreenTextTargetSchema.parse(await runtime.locateScreenText(ScreenTextLocateRequestSchema.parse(message.input)));
   else if(message.method==='screenTextInput'&&runtime.screenTextInput)value=await runtime.screenTextInput(ScreenTextInputSchema.parse(message.input));
   else if(message.method==='watch'&&runtime.watch)value=await runtime.watch(message.input);
   else if(message.method==='screenshot'){
    const input=ScreenshotAssertionSchema.parse(message.input),baseline=Buffer.from(input.baseline,'base64');
    if(baseline.length>8*1024*1024||baseline.toString('base64')!==input.baseline||!this.request.bundle?.inputs.some(file=>file.sha256===input.sha256))throw new Error('Screenshot baseline is outside the frozen input bundle');
    // Only the device owner may persist the baseline and compare observations.
    if(!runtime.screenshot)throw new Error('Screenshot assertions are unavailable');
    value=await runtime.screenshot(input);
   }
   else if(message.method==='registeredActionEvent'&&runtime.registeredActionEvent)value=await runtime.registeredActionEvent(message.input);
   else if(message.method==='webview'&&runtime.webview)value=await runtime.webview(message.input);
   else if(message.method==='deviceOperation'&&runtime.deviceOperation)value=await runtime.deviceOperation(message.input);
   else if(message.method==='attach'&&runtime.attach)value=await runtime.attach(message.title,message.input);
   else if(message.method==='event'&&runtime.event)value=await runtime.event(message.input);
   else throw new Error('Unknown code worker operation');
   if(this.active===active)this.post({type:'result',id:message.id,value});
  }catch(error){
   const detail=error as {code?:unknown;diagnostic?:unknown;dispatched?:unknown};
   if(this.active===active)this.post({type:'result',id:message.id,error:{message:error instanceof Error?error.message:String(error),...(typeof detail?.code==='string'?{code:detail.code}:{}),...(detail?.diagnostic?{diagnostic:detail.diagnostic}:{}),...(detail?.dispatched===false?{dispatched:false}:{})}});
  }
 }
 async prepare():Promise<void>{
  if(this.dead||this.closing||this.active)throw new CodeExecutionError('Code worker cannot prepare in its current state','unknown');
  let timer:ReturnType<typeof setTimeout>|undefined;
  try{await Promise.race([this.ready,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(new CodeExecutionError('Code worker startup exceeded its setup budget','unknown')),30000);})]);if(this.dead||this.closing)throw new CodeExecutionError('Code worker closed during preparation','unknown');}finally{clearTimeout(timer);}
 }
 execute(testId:string,codeHash:string,runtime:TestRuntime,last=false):Promise<void>{
  if(this.dead||this.closing||this.active)return Promise.reject(new CodeExecutionError('Code worker is unavailable','unknown'));
  return new Promise((resolve,reject)=>{
   const id=++this.sequence;let forced:ReturnType<typeof setTimeout>|undefined,cancelled=false;
   const cancel=()=>{if(cancelled)return;cancelled=true;this.post({type:'cancel',reason:'Code test cancelled or timed out'});forced=setTimeout(()=>this.crashed(new Error('Code worker teardown did not complete within its budget')),(this.request.teardownTimeoutMs??5000)+500);};
   const timer=setTimeout(cancel,Math.max(1,runtime.deadline-Date.now()));runtime.signal.addEventListener('abort',cancel,{once:true});
   this.active={id,runtime,resolve:()=>cancelled?reject(new CodeExecutionError('Code test cancelled','complete')):resolve(),reject,dispose:()=>{clearTimeout(timer);clearTimeout(forced);runtime.signal.removeEventListener('abort',cancel);}};
   void this.ready.then(()=>{if(this.active?.id!==id)return;if(runtime.signal.aborted||cancelled){const active=this.active;this.active=undefined;active.dispose();this.dead=true;void this.terminate().then(()=>active.reject(new CodeExecutionError('Code test cancelled before execution','complete')),error=>active.reject(new CodeExecutionError(String(error),'unknown')));return;}this.post({type:'execute',requestId:id,testId,codeHash,deadline:runtime.deadline,variables:this.request.variables,last});},error=>this.crashed(error));
   if(runtime.signal.aborted)cancel();
  });
 }
 close():Promise<void>{
  if(this.closing)return this.closing;
  this.closing=(async()=>{if(this.dead){await this.terminate();return;}if(this.active)throw new CodeExecutionError('Cannot close a worker with an active test','unknown');
   let startupTimer:ReturnType<typeof setTimeout>|undefined;
   try{await Promise.race([this.ready,new Promise<never>((_,reject)=>{startupTimer=setTimeout(()=>reject(new Error('Code worker startup did not finish')),30000);})]);clearTimeout(startupTimer);
    await new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(new CodeExecutionError('Worker fixture teardown exceeded its budget','unknown')),(this.request.teardownTimeoutMs??5000)+500);this.closeResolve=()=>{clearTimeout(timer);resolve();};this.closeReject=error=>{clearTimeout(timer);reject(error);};this.post({type:'close'});});
   }finally{clearTimeout(startupTimer);this.dead=true;await this.terminate();}
  })();return this.closing;
 }
}
