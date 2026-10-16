import {AsyncLocalStorage} from 'node:async_hooks';
import {ActionRejectedError,UnknownActionOutcomeError} from './errors.js';
import type {ActionExecutionOptions} from './driver.js';

/** Stop admission between native calls without abandoning an admitted call. */
export class NativeActionScope {
 private readonly current=new AsyncLocalStorage<{options:ActionExecutionOptions;dispatches:number}>();
 async run<T>(options:ActionExecutionOptions|undefined,work:()=>Promise<T>):Promise<T>{
  const scope={options:options??{deadline:Infinity},dispatches:0};
  return this.current.run(scope,async()=>{
   this.check();
   try{const result=await work();this.check();return result;}
   catch(error){if(scope.dispatches>0&&error instanceof ActionRejectedError)throw new UnknownActionOutcomeError('Native action was dispatched before its later guard failed; no replay',{cause:error});throw error;}
  });
 }
 check(){
  const scope=this.current.getStore();if(!scope)return;
  const cancelled=scope.options.signal?.aborted,expired=Date.now()>=scope.options.deadline;
  if(!cancelled&&!expired)return;
  const message=cancelled?'Native action was cancelled':'Native action deadline expired';
  const cause=cancelled?scope.options.signal!.reason:undefined;
  if(scope.dispatches>0)throw new UnknownActionOutcomeError(message+' after input dispatch; no further native calls admitted',{cause});
  throw new ActionRejectedError(message+' before input dispatch',{cause});
 }
 async step<T>(work:()=>Promise<T>,mutating=false,notDispatched?:(result:T)=>boolean):Promise<T>{
  this.check();const scope=this.current.getStore();if(scope&&mutating)scope.dispatches++;
  // Do not abort the transport: an admitted native operation still owns the
  // device until its acknowledgement or existing transport timeout settles.
  try{const result=await work();if(scope&&mutating&&notDispatched?.(result))scope.dispatches--;return result;}
  catch(error){if(scope&&mutating&&error instanceof ActionRejectedError)scope.dispatches--;throw error;}
 }
}
