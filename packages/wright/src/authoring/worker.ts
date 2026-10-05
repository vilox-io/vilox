import {parentPort,workerData} from 'node:worker_threads';
import {collectLocal} from './runner.js';
import {executeDefinition} from './dsl.js';
import {CodeExecutionError,type TestRuntime} from '../execution.js';
import type {WorkerRequest} from './worker-client.js';

const port=parentPort!;
const request=workerData as WorkerRequest,controller=new AbortController();
let sequence=0;
const pending=new Map<number,{resolve:(value:any)=>void;reject:(error:Error)=>void}>();
port.on('message',message=>{
  if(message.type==='cancel'){controller.abort(new Error(message.reason??'Run cancelled'));return;}
  if(message.type==='result'){const waiter=pending.get(message.id);if(!waiter)return;pending.delete(message.id);message.error?waiter.reject(new Error(message.error)):waiter.resolve(message.value);}
});
const operation=(method:string,input?:unknown,title?:string)=>new Promise<any>((resolve,reject)=>{
  if(controller.signal.aborted){reject(new Error('Run cancelled'));return;}
  const id=++sequence;pending.set(id,{resolve,reject});port.postMessage({type:'operation',method,id,input,title});
});
try{
  const collected=await collectLocal(request.config,request.selection);
  if(request.mode==='collect')port.postMessage({type:'complete',value:{...collected,definitions:collected.definitions.map(d=>({testCase:d.testCase,titlePath:d.titlePath}))}});
  else{
    const definition=collected.definitions.find(d=>d.testCase.id===request.testId);
    if(!definition||definition.testCase.codeHash!==request.codeHash)throw new Error('Test source changed after collection');
    const runtime:TestRuntime={signal:controller.signal,deadline:request.deadline!,action:(title,input)=>operation('action',input,title),check:input=>operation('check',input),observe:()=>operation('observe')};
    await executeDefinition(definition,runtime,request.variables,collected.config.teardownTimeoutMs);
    port.postMessage({type:'complete'});
  }
}catch(error){port.postMessage({type:'failed',error:error instanceof Error?error.message:String(error),cleanup:error instanceof CodeExecutionError?error.cleanup:'unknown'});}
