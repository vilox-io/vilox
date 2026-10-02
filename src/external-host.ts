import {createHash,randomBytes,timingSafeEqual} from 'node:crypto';
import {z} from 'zod';
import {Store} from './store.js';

export const ExecutionModeSchema=z.enum(['managed','external']);
export type ExecutionMode=z.infer<typeof ExecutionModeSchema>;
export function executionMode(value:unknown,inherited?:ExecutionMode):ExecutionMode{return ExecutionModeSchema.parse(value??inherited??'managed');}
export function assertExecutionMode(value:unknown,inherited?:ExecutionMode){
  const mode=executionMode(undefined,inherited);
  if(value!==undefined&&executionMode(value)!==mode)throw Error('Execution mode cannot change during continuation; create a new work instead');
  return mode;
}
const hashToken=(token:string)=>createHash('sha256').update(token).digest('hex');
/** Persisted metadata is not itself admission: the live deferred owner must also authorize the call. */
export function assertExternalClaim(task:any,token:unknown){
  if(task.executionMode!=='external')return;
  const claim=task.externalClaim;
  if(typeof token!=='string'||!claim||claim.status!=='active'||typeof claim.tokenHash!=='string')throw Error('A valid external task claim token is required');
  const actual=Buffer.from(hashToken(token),'hex'),expected=Buffer.from(claim.tokenHash,'hex');
  if(actual.length!==expected.length||!timingSafeEqual(actual,expected))throw Error('Invalid external task claim token');
}
interface Owner {
  done:Promise<void>;resolve:()=>void;reject:(error:unknown)=>void;
  operations:Set<Promise<unknown>>;admitted:boolean;cancelled:boolean;claimed:boolean;tokenHash?:string;
  terminal?:Promise<any>;claimPending?:Promise<void>;cancelCleanup?:Promise<void>;cancelFailure?:unknown;settled:boolean;failure?:unknown;
}

/** No launcher, model, timer or polling. One deferred owner per explicitly external task. */
export class ExternalHost {
  readonly ownerId=randomBytes(32).toString('hex');
  private owners=new Map<string,Owner>();
  private claiming=new Set<string>();
  private stopping=false;
  constructor(private store:Store,private cleanup:(taskId:string)=>Promise<void>){}
  has(taskId:string){return this.owners.has(taskId);}
  register(taskId:string){
    if(this.stopping)throw Error('External executor is closing');
    if(this.owners.has(taskId))throw Error('External task is already registered');
    let resolve!:()=>void,reject!:(error:unknown)=>void;
    const done=new Promise<void>((yes,no)=>{resolve=yes;reject=no;});void done.catch(()=>{});
    this.owners.set(taskId,{done,resolve,reject,operations:new Set(),admitted:false,cancelled:false,claimed:false,settled:false});
  }
  async authorize(taskId:string){
    const owner=this.owners.get(taskId);
    if(this.stopping||!owner||owner.claimed||owner.cancelled||owner.settled||this.claiming.has(taskId))throw Error('External task is unavailable');
    this.claiming.add(taskId);
    let settled!:()=>void;owner.claimPending=new Promise<void>(resolve=>{settled=resolve;});
    try{
      const task=await this.store.get<any>('tasks',taskId);
      if(task.executionMode!=='external'||task.externalOwnerId!==this.ownerId||task.status!=='pending'||task.externalClaim)throw Error('Only an unclaimed pending external task can be authorized');
      task.toolsAuthorizedAt??=new Date().toISOString();await this.store.put('tasks',taskId,task);return task;
    }finally{this.claiming.delete(taskId);settled();owner.claimPending=undefined;}
  }
  async claim(taskId:string,executor:unknown){
    const label=z.string().trim().min(1).max(200).parse(executor);
    if(this.stopping||this.claiming.has(taskId))throw Error('External task is unavailable or is being claimed');
    const owner=this.owners.get(taskId);
    if(!owner||owner.claimed||owner.cancelled||owner.terminal||owner.settled)throw Error('External task is unavailable or already claimed');
    this.claiming.add(taskId);
    let claimSettled!:()=>void;owner.claimPending=new Promise<void>(resolve=>{claimSettled=resolve;});
    try{
      const task=await this.store.get<any>('tasks',taskId);
      if(task.executionMode!=='external'||task.externalOwnerId!==this.ownerId||task.status!=='pending'||!task.toolsAuthorizedAt)throw Error('Only an authorized pending external task can be claimed');
      const token=randomBytes(32).toString('base64url'),tokenHash=hashToken(token);
      task.status='running';task.startedAt=new Date().toISOString();
      task.externalClaim={executor:label,ownerId:this.ownerId,tokenHash,status:'active',claimedAt:task.startedAt};
      await this.store.put('tasks',taskId,task);
      if(this.stopping||owner.cancelled)throw Error('External task was cancelled while being claimed');
      owner.claimed=true;owner.tokenHash=tokenHash;owner.admitted=true;
      return{taskId,executor:label,taskClaimToken:token};
    }finally{this.claiming.delete(taskId);claimSettled();owner.claimPending=undefined;}
  }
  private assertOwner(taskId:string,token:unknown){
    const owner=this.owners.get(taskId);
    if(this.stopping||!owner||!owner.admitted||owner.cancelled||owner.settled||typeof token!=='string'||owner.tokenHash!==hashToken(token))throw Error('External task claim is missing, stale or no longer admitted');
    return owner;
  }
  operation<T>(taskId:string,token:unknown,fn:()=>Promise<T>):Promise<T>{
    const owner=this.assertOwner(taskId,token);
    const pending=Promise.resolve().then(fn);owner.operations.add(pending);
    void pending.then(()=>owner.operations.delete(pending),()=>owner.operations.delete(pending));return pending;
  }
  complete(taskId:string,token:unknown,validate:()=>Promise<any>):Promise<any>{
    const owner=this.assertOwner(taskId,token);owner.admitted=false;
    const pending=this.finish(taskId,owner,validate);owner.terminal=pending;
    void pending.then(()=>{if(owner.terminal===pending)owner.terminal=undefined;},()=>{if(owner.terminal===pending)owner.terminal=undefined;});return pending;
  }
  cancel(taskId:string):Promise<void>{
    const owner=this.owners.get(taskId);if(!owner)throw Error('External task has no current owner');
    owner.cancelled=true;owner.admitted=false;
    if(owner.settled&&!owner.failure)return Promise.resolve();
    if(!owner.cancelCleanup){owner.cancelFailure=undefined;owner.cancelCleanup=this.cleanup(taskId).catch(error=>{owner.cancelFailure=error;});}
    if(owner.terminal){const result=owner.terminal.then(()=>{});void result.catch(()=>{});return result;}
    const pending=this.finish(taskId,owner);owner.terminal=pending;
    void pending.then(()=>{if(owner.terminal===pending)owner.terminal=undefined;},()=>{if(owner.terminal===pending)owner.terminal=undefined;});
    // Missions request cancellation synchronously, then wait on the authoritative deferred.
    const result=pending.then(()=>{});void result.catch(()=>{});return result;
  }
  private async finish(taskId:string,owner:Owner,validate?:()=>Promise<any>){
    // cancel() immediately aborts owned reads/runs; then wait for every admitted operation.
    await Promise.allSettled([...owner.operations]);
    await owner.cancelCleanup;
    // A claim's pending store write is also owned. Do not let it resurrect admission.
    await owner.claimPending;
    let result:any;
    if(validate&&!owner.cancelled){
      try{result=await validate();}
      catch(error){if(!owner.cancelled){owner.admitted=true;throw error;}}
    }
    await owner.cancelCleanup;
    let failure:unknown=owner.cancelFailure;
    if(!failure)try{await this.cleanup(taskId);}catch(error){failure=error;}
    try{
      const current=await this.store.get<any>('tasks',taskId);
      // Preserve validated evidence and known failures even when owned cleanup fails.
      const task={...current,...(result??{}),externalClaim:current.externalClaim};
      if(owner.cancelled||failure||!result){task.status='blocked';task.verdict=task.verdict==='failed'?'failed':'blocked';task.summary=owner.cancelled?'External execution cancelled':String(failure??'External execution stopped');}
      task.endedAt=new Date().toISOString();
      if(task.externalClaim)task.externalClaim={...task.externalClaim,status:'revoked',invalidatedAt:task.endedAt};
      task.executorCleanup={status:failure?'failed':'complete',...(failure?{reason:String(failure)}:{}),updatedAt:task.endedAt};
      await this.store.put('tasks',taskId,task);
      // Cancellation can arrive during cleanup or the publication write. Its owned
      // abort/drain must settle before either completion or the mission waiter does.
      await owner.cancelCleanup;failure??=owner.cancelFailure;
      if(owner.cancelled&&task.status==='completed'||failure&&task.executorCleanup.status!=='failed'){
        task.status='blocked';task.verdict=task.verdict==='failed'?'failed':'blocked';task.summary=owner.cancelled?'External execution cancelled':String(failure);
        task.executorCleanup={status:failure?'failed':'complete',...(failure?{reason:String(failure)}:{}),updatedAt:new Date().toISOString()};
        await this.store.put('tasks',taskId,task);
      }
      owner.failure=failure;owner.settled=true;owner.cancelCleanup=undefined;
      if(failure){owner.reject(failure);throw failure;}
      owner.resolve();return task;
    }catch(error){owner.failure=error;owner.settled=true;owner.cancelCleanup=undefined;owner.reject(error);throw error;}
  }
  async wait(taskId:string){const owner=this.owners.get(taskId);if(!owner)throw Error('External task has no current owner');await owner.done;if(owner.failure)throw owner.failure;}
  stopAdmission(){
    this.stopping=true;
    for(const [key,owner] of this.owners)if(!owner.settled){owner.cancelled=true;owner.admitted=false;void this.cancel(key).catch(()=>{});}
  }
  async close(){
    this.stopAdmission();
    const outcomes=await Promise.allSettled([...this.owners].filter(([,owner])=>!owner.settled||owner.failure).map(([key])=>this.cancel(key)));
    const failures=outcomes.flatMap(outcome=>outcome.status==='rejected'?[outcome.reason]:[]);
    if(failures.length)throw new AggregateError(failures,'External executor cleanup is incomplete');
  }
  async recover(){
    for(const task of await this.store.list<any>('tasks'))if(task.executionMode==='external'&&['pending','running'].includes(task.status)){
      task.status='blocked';task.verdict=task.verdict==='failed'?'failed':'blocked';task.error='External service owner interrupted; old claim revoked, no actions will be replayed';task.endedAt=new Date().toISOString();
      if(task.externalClaim)task.externalClaim={...task.externalClaim,status:'revoked',invalidatedAt:task.endedAt};
      await this.store.put('tasks',task.id,task);
    }
  }
}
