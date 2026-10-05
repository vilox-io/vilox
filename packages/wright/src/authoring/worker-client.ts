import {Worker} from 'node:worker_threads';
import {CodeExecutionError,type TestRuntime} from '../execution.js';
import type {RunSelection} from './runner.js';

export interface WorkerRequest {
  mode:'collect'|'execute';config:string;selection:RunSelection;
  teardownTimeoutMs?:number;deadline?:number;testId?:string;codeHash?:string;variables?:Record<string,string>;
}
/** User test code is isolated; all device operations remain in the owning Service. */
export function runWorker<T>(request:WorkerRequest,timeoutMs:number,runtime?:TestRuntime,signal=runtime?.signal):Promise<T>{
  return new Promise((resolve,reject)=>{
    const worker=new Worker(new URL('./worker.js',import.meta.url),{workerData:{...request,deadline:Date.now()+timeoutMs},stdout:true,stderr:true});
    worker.stdout.resume();worker.stderr.resume();
    let settled=false,cancelTimer:ReturnType<typeof setTimeout>|undefined;
    const finish=(error:Error|undefined,value?:T)=>{
      if(settled)return;settled=true;clearTimeout(timer);clearTimeout(cancelTimer);signal?.removeEventListener('abort',cancel);
      void worker.terminate().then(()=>error?reject(error):resolve(value!),reject);
    };
    const timer=setTimeout(()=>cancel('Code worker exceeded its time budget'),timeoutMs);
    const cancel=(reason:unknown='Code worker cancelled')=>{if(cancelTimer)return;worker.postMessage({type:'cancel',reason:typeof reason==='string'?reason:'Code worker cancelled'});cancelTimer=setTimeout(()=>finish(new CodeExecutionError(typeof reason==='string'?reason:'Code worker cancelled','unknown')),(request.mode==='collect'?0:request.teardownTimeoutMs??5000)+500);};
    signal?.addEventListener('abort',cancel,{once:true});if(signal?.aborted)cancel();
    worker.on('error',error=>finish(error instanceof Error?error:new Error(String(error))));
    worker.on('exit',code=>{if(!settled)finish(new Error(`Code worker exited without a result (${code})`));});
    worker.on('message',async message=>{
      if(settled)return;
      if(message.type==='complete'){finish(cancelTimer?new CodeExecutionError('Code worker cancelled','complete'):undefined,message.value);return;}
      if(message.type==='failed'){finish(new CodeExecutionError(message.error,['complete','failed'].includes(message.cleanup)?message.cleanup:'unknown'));return;}
      if(message.type!=='operation'||!runtime)return;
      try{
        let value:unknown;
        if(message.method==='action')value=await runtime.action(message.title,message.input);
        else if(message.method==='check')value=await runtime.check(message.input);
        else if(message.method==='observe')value=await runtime.observe();
        else throw new Error('Unknown code worker operation');
        if(!settled)worker.postMessage({type:'result',id:message.id,value});
      }catch(error){if(!settled)worker.postMessage({type:'result',id:message.id,error:error instanceof Error?error.message:String(error)});}
    });
  });
}
