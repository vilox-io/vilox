/** A deadline stops admission and waiting; it never certifies native resource cleanup. */
export class BudgetExceededError extends Error {
  readonly code='TIMEOUT';
  constructor(readonly phase:string,readonly timeoutMs:number){super(`${phase} exceeded its ${timeoutMs} ms budget`);this.name='BudgetExceededError';}
}
/** Zero disables the local action limit; the owning case remains bounded. */
export function actionDeadline(timeoutMs:number,caseDeadline:number){return timeoutMs===0?caseDeadline:Math.min(caseDeadline,Date.now()+timeoutMs);}
export class ExecutionBudget {
  readonly signal:AbortSignal;
  readonly deadline:number;
  private readonly started=performance.now();
  private timer?:ReturnType<typeof setTimeout>;
  constructor(readonly phase:string,readonly timeoutMs:number|undefined,parent?:AbortSignal){
    const controller=new AbortController();
    this.deadline=timeoutMs===undefined?Infinity:Date.now()+timeoutMs;
    this.signal=parent?AbortSignal.any([parent,controller.signal]):controller.signal;
    if(timeoutMs!==undefined)this.timer=setTimeout(()=>controller.abort(new BudgetExceededError(phase,timeoutMs)),Math.max(0,timeoutMs));
  }
  get expired(){return this.timeoutMs!==undefined&&performance.now()-this.started>=this.timeoutMs;}
  check(){this.signal.throwIfAborted();if(this.expired)throw new BudgetExceededError(this.phase,this.timeoutMs!);}
  async step<T>(work:()=>Promise<T>){
    this.check();const task=work(),value=await new Promise<T>((resolve,reject)=>{const abort=()=>reject(this.signal.reason);this.signal.addEventListener('abort',abort,{once:true});task.then(resolve,reject).finally(()=>this.signal.removeEventListener('abort',abort));if(this.signal.aborted)abort();});
    this.check();return value;
  }
  close(){clearTimeout(this.timer);}
}

/** Assertion time includes its first native sample and review, using monotonic elapsed time. */
export class AssertionDeadline {
  private readonly started=performance.now();
  private readonly allowance:number;
  readonly deadline:number;
  constructor(readonly timeoutMs:number,caseDeadline:number){
    const now=Date.now(),caseRemaining=Math.max(0,caseDeadline-now);
    this.allowance=timeoutMs===0?caseRemaining:Math.min(timeoutMs,caseRemaining);
    this.deadline=now+this.allowance;
  }
  get elapsedMs(){return performance.now()-this.started;}
  get budgetMs(){return this.allowance;}
  get remainingMs(){return Math.max(0,Math.min(this.allowance-this.elapsedMs,this.deadline-Date.now()));}
  get expired(){return this.remainingMs<=0;}
  accepts(){return this.elapsedMs<=this.allowance&&Date.now()<=this.deadline;}
}
