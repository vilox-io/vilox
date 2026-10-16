import {SourceBundle} from './bundle.js';
import {collectLocal} from './runner.js';
import {executeDefinition,SuiteLifecycle} from './dsl.js';
import {FixtureCleanupError,WorkerFixtures} from './fixtures.js';
import {CodeExecutionError,type TestRuntime} from '../execution.js';
import type {WorkerRequest} from './worker-client.js';
import path from 'node:path';
import {AsyncLocalStorage} from 'node:async_hooks';
import type {RuntimeAgentTools} from '../execution.js';

const request=await new Promise<WorkerRequest>(resolve=>process.once('message',(message:any)=>resolve(message.request)));
const port={postMessage:(message:unknown)=>{if(process.connected)process.send!(message);},on:(_event:string,listener:(message:any)=>void)=>process.on('message',listener)},workers=new WorkerFixtures(request.workerInfo),suites=new SuiteLifecycle();
let sequence=0,controller=new AbortController(),requestId=0,busy=false,closing=false,cleanupUnknown=false;
const pending=new Map<number,{resolve:(value:any)=>void;reject:(error:Error)=>void}>();
const tools=new Map<number,RuntimeAgentTools>(),toolCall=new AsyncLocalStorage<number>();let activeRuntime:TestRuntime|undefined;
const operation=(epoch:number,signal:AbortSignal,method:string,input?:unknown,title?:string,extra?:object)=>new Promise<any>((resolve,reject)=>{
 const audit=['attach','event'].includes(method)||method==='registeredActionEvent'&&(input as {phase?:string})?.phase!=='started';
 if(epoch!==requestId||(closing||signal.aborted)&&!audit){reject(new Error('Test execution has ended'));return;}
 const id=++sequence;pending.set(id,{resolve,reject});port.postMessage({type:'operation',requestId:epoch,method,id,input,title,toolCallId:toolCall.getStore(),...extra});
});
const failure=(error:unknown)=>({error:error instanceof Error?error.message:String(error),cleanup:error instanceof CodeExecutionError?error.cleanup:'unknown',code:(error as {code?:string})?.code});
let sourceBundle:SourceBundle|undefined,collected:Awaited<ReturnType<typeof collectLocal>>;
async function closeScopes(runtime?:TestRuntime){
 if(cleanupUnknown)throw new CodeExecutionError('Unsettled test teardown fences suite and worker resources','unknown');
 const signal=AbortSignal.timeout(request.teardownTimeoutMs??5000),errors=[...await suites.close(signal,runtime)];
 if(!errors.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown'))errors.push(...await workers.close(signal));
 if(errors.length){cleanupUnknown=errors.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown');throw new CodeExecutionError(errors.map(error=>error instanceof Error?error.message:String(error)).join('; '),cleanupUnknown?'unknown':'failed');}
}
async function execute(input:{requestId:number;testId:string;codeHash:string;deadline:number;variables?:Record<string,string>;last?:boolean}){
 if(busy||closing){port.postMessage({type:'failed',requestId:input.requestId,...failure(new Error('Worker is unavailable'))});return;}
 busy=true;requestId=input.requestId;controller=new AbortController();const signal=controller.signal;let runtime:TestRuntime|undefined;
 try{
  sourceBundle!.verify();const definition=collected.definitions.find(d=>d.testCase.id===input.testId);
  if(!definition||definition.testCase.codeHash!==input.codeHash)throw new Error('Test source changed after collection');
  const call=(method:string,data?:unknown,title?:string)=>operation(input.requestId,signal,method,data,title);
  runtime={signal,deadline:input.deadline,action:(title,data)=>call('action',data,title),check:(data,options)=>call('check',{check:data,options}),assertValue:data=>call('assertValue',data),observe:options=>call('observe',options),query:input=>call('query',input),watch:input=>call('watch',input),registeredActionEvent:input=>call('registeredActionEvent',input),webview:input=>call('webview',input),deviceOperation:input=>call('deviceOperation',input),attach:(name,data)=>call('attach',data,name),event:data=>call('event',data)};
  runtime.loadBaseline=async file=>{const {bytes,sha256}=sourceBundle!.readDeclaredInput(path.resolve(path.dirname(request.config),file));return{baseline:bytes.toString('base64'),sha256};};
  runtime.screenshot=input=>call('screenshot',input);
  runtime.locate=input=>call('locate',input);
  runtime.screenText=input=>call('screenText',input);
  runtime.screenTextConditions=input=>call('screenTextConditions',input);
  runtime.snapshot=input=>call('snapshot',input);
  runtime.locateScreenText=input=>call('locateScreenText',input);
  runtime.screenTextInput=input=>call('screenTextInput',input);
  runtime.action=async(title,data,registered)=>{
   if(!registered)return call('action',data,title);
   const registrationId=++sequence;tools.set(registrationId,registered);
   try{return await operation(input.requestId,signal,'action',data,title,{registrationId,tools:registered.definitions});}
   finally{tools.delete(registrationId);}
  };
  activeRuntime=runtime;
  await executeDefinition(definition,runtime,input.variables,collected.config.teardownTimeoutMs,workers,suites);
  if(input.last){closing=true;await closeScopes(runtime);sourceBundle?.close();}
  port.postMessage({type:'complete',requestId:input.requestId});
 }catch(error){
  closing=true;cleanupUnknown||=error instanceof CodeExecutionError&&error.cleanup==='unknown';
  // A timeout cannot authorize broader user-resource teardown while the failed
  // test can still use those prerequisites. The parent terminates this worker.
  if(!cleanupUnknown)try{await closeScopes(runtime);}catch(cleanup){error=new CodeExecutionError(failure(error).error+'; '+failure(cleanup).error,cleanup instanceof CodeExecutionError?cleanup.cleanup:'unknown');}
  cleanupUnknown||=error instanceof CodeExecutionError&&error.cleanup==='unknown';
  sourceBundle?.close();port.postMessage({type:'failed',requestId:input.requestId,...failure(error)});
 }
 finally{controller.abort(new Error('Test execution ended'));tools.clear();activeRuntime=undefined;busy=false;}
}
port.on('message',message=>{
 if(message.type==='invoke-tool'){
  const registered=tools.get(message.registrationId);
  if(message.requestId!==requestId||!registered||!activeRuntime||closing||controller.signal.aborted){port.postMessage({type:'tool-result',requestId:message.requestId,toolCallId:message.toolCallId,error:{message:'Agent tool registration is no longer active'}});return;}
  void toolCall.run(message.toolCallId,()=>registered.invoke(message.name,message.input,activeRuntime!)).then(
   value=>port.postMessage({type:'tool-result',requestId:message.requestId,toolCallId:message.toolCallId,value}),
   error=>port.postMessage({type:'tool-result',requestId:message.requestId,toolCallId:message.toolCallId,error:{message:failure(error).error,code:failure(error).code}}),
  );return;
 }
 if(message.type==='cancel'){controller.abort(new Error(message.reason??'Run cancelled'));return;}
 if(message.type==='result'){const waiter=pending.get(message.id);if(!waiter)return;pending.delete(message.id);if(message.error){const detail=message.error;waiter.reject(Object.assign(new Error(detail.message),{code:detail.code,diagnostic:detail.diagnostic,...(detail.dispatched===false?{dispatched:false}:{})}));}else waiter.resolve(message.value);return;}
 if(message.type==='execute'){void execute(message);return;}
 if(message.type==='close'){void(async()=>{if(busy)throw Error('Cannot close an executing worker');closing=true;await closeScopes();sourceBundle?.close();port.postMessage({type:'closed'});})().catch(error=>port.postMessage({type:'close-failed',...failure(error)}));}
});
try{
 if(request.mode!=='collect'&&!request.bundle)throw new Error('Code execution requires a frozen test bundle');
 sourceBundle=new SourceBundle(request.bundle);collected=await collectLocal(request.config,request.selection,sourceBundle);
 if(request.mode==='collect'){port.postMessage({type:'complete',value:{...collected,definitions:collected.definitions.map(d=>({testCase:d.testCase,titlePath:d.titlePath,selection:d.selection}))}});sourceBundle.close();}
 else port.postMessage({type:'ready'});
}catch(error){sourceBundle?.close();port.postMessage({type:'failed',...failure(error)});}

// Lost IPC cannot grant teardown authority while authored work still owns its
// prerequisites. Exit with unknown cleanup; only an idle worker closes scopes.
process.on('disconnect',()=>{controller.abort(new Error('Device owner disconnected'));closing=true;if(busy||cleanupUnknown){cleanupUnknown=true;process.exit(2);return;}const deadline=setTimeout(()=>process.exit(2),(request.teardownTimeoutMs??5000)+500);void closeScopes().then(()=>{clearTimeout(deadline);process.exit(0);},()=>{clearTimeout(deadline);process.exit(2);});});
