/** A deadline stops admission and waiting; it never certifies native resource cleanup. */
export class BudgetExceededError extends Error {
  readonly code='TIMEOUT';
  constructor(readonly phase:string,readonly timeoutMs:number){super(`${phase} exceeded its ${timeoutMs} ms budget`);this.name='BudgetExceededError';}
}
export class ExecutionBudget {
  readonly signal:AbortSignal;
  readonly deadline:number;
  private timer?:ReturnType<typeof setTimeout>;
  constructor(readonly phase:string,readonly timeoutMs:number|undefined,parent?:AbortSignal){
    const controller=new AbortController();
    this.deadline=timeoutMs===undefined?Infinity:Date.now()+timeoutMs;
    this.signal=parent?AbortSignal.any([parent,controller.signal]):controller.signal;
    if(timeoutMs!==undefined)this.timer=setTimeout(()=>controller.abort(new BudgetExceededError(phase,timeoutMs)),Math.max(0,timeoutMs));
  }
  check(){this.signal.throwIfAborted();if(Date.now()>=this.deadline)throw new BudgetExceededError(this.phase,this.timeoutMs!);}
  async step<T>(work:()=>Promise<T>){
    this.check();const task=work(),value=await new Promise<T>((resolve,reject)=>{const abort=()=>reject(this.signal.reason);this.signal.addEventListener('abort',abort,{once:true});task.then(resolve,reject).finally(()=>this.signal.removeEventListener('abort',abort));if(this.signal.aborted)abort();});
    this.check();return value;
  }
  close(){clearTimeout(this.timer);}
}
