import {ExternalHost} from './external-host.js';
import {taskBootstrap} from './task-bootstrap.js';
import {hostPrompt} from './host-prompt.js';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdir, access } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Store } from './store.js';
import { runCommand } from './devices.js';
import {workActivity} from './work-activity.js';

interface HostRunnerOptions {
  spawn?:(binary:string,args:string[],options:Parameters<typeof spawn>[2])=>ChildProcess;
  terminateTimeoutMs?:number;killTimeoutMs?:number;idleTimeoutMs?:number;idlePollMs?:number;taskTimeoutMs?:number;
}

/** User-started product execution through an existing, independently authenticated Codex CLI. */
export class HostRunner {
  private settled=new Map<string,Promise<void>>();
  private starting=new Map<string,Promise<any>>();
  private running=new Map<string,ChildProcess>();
  private stops=new Map<string,(reason:string)=>void>();
  private failures=new Map<string,unknown>();
  private finalizers=new Map<string,()=>Promise<void>>();
  private cancelled=new Set<string>();
  private stopping=false;private closing?:Promise<void>;
  readonly external:ExternalHost;
  constructor(private store:Store,private cleanup?:(taskId:string)=>Promise<void>,private options:HostRunnerOptions={}){this.external=new ExternalHost(store,async taskId=>{await this.cleanup?.(taskId);});}
  stopAdmission(){this.stopping=true;this.external.stopAdmission();}
  start(taskId:string):Promise<any>{
    if(this.stopping)return Promise.reject(new Error('执行器正在关闭，不能启动新任务'));
    if(this.starting.has(taskId))return Promise.reject(new Error('任务正在启动'));
    const pending=this.startOwned(taskId).catch(async error=>{
      if(this.stopping||this.cancelled.has(taskId)){
        const task=await this.store.get<any>('tasks',taskId);
        if(['pending','running'].includes(task.status)){task.status='blocked';task.error='执行任务在进程启动前已停止';task.endedAt=new Date().toISOString();await this.store.put('tasks',taskId,task);}
      }
      throw error;
    }).finally(()=>{this.starting.delete(taskId);this.cancelled.delete(taskId);});
    this.starting.set(taskId,pending);return pending;
  }
  private async startOwned(taskId:string){
    if(this.running.has(taskId))throw new Error('任务已在运行');
    const task=await this.store.get<any>('tasks',taskId);
    if(task.status!=='pending')throw new Error('仅待执行任务可以启动；重试请创建新任务以保留原结果');
    if(task.executionMode==='external'){
      if(!this.external.has(taskId)||task.externalOwnerId!==this.external.ownerId||task.externalClaim)throw Error('External task has no unclaimed current owner');
      return task; // Tool authorization is not permission to launch a worker.
    }
    const workspace=this.store.file('host-workspace');await mkdir(workspace,{recursive:true,mode:0o700});
    await runCommand('git',['init','--quiet',workspace]);
    const cli=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'cli.js');
    const toml=(v:unknown)=>JSON.stringify(v);
    const args=['exec','--json','--sandbox','read-only','-C',workspace,
      '-c',`mcp_servers.vela.command=${toml(process.execPath)}`,
      '-c',`mcp_servers.vela.args=${toml([cli,'--home',this.store.root,'mcp'])}`,
      '-c','mcp_servers.vela.required=true',
      '-c','mcp_servers.vela.tool_timeout_sec=180',
      '-c',`mcp_servers.vela.env.MTEST_TASK_ID=${toml(taskId)}`,
      '-c','mcp_servers.vela.default_tools_approval_mode="approve"',
      '-c','mcp_servers.vela.env.ELECTRON_RUN_AS_NODE="1"','-'];
    const prompt=hostPrompt(task.kind,taskId);
    let executable=process.env.MTEST_CODEX_PATH??'codex';
    if(!process.env.MTEST_CODEX_PATH)for(const candidate of ['/opt/homebrew/bin/codex','/usr/local/bin/codex']){try{await access(candidate);executable=candidate;break;}catch{}}
    task.status='running';task.startedAt=new Date().toISOString();await this.store.put('tasks',taskId,task);
    if(this.stopping||this.cancelled.has(taskId))throw Error('执行任务在进程启动前已停止');
    // A dedicated process group confines termination to this executor and its MCP children.
    const grouped=process.platform!=='win32';
    let child:ChildProcess;
    try{child=(this.options.spawn??spawn)(executable,args,{cwd:workspace,stdio:['pipe','pipe','pipe'],env:{...process.env},detached:grouped});}
    catch(error){task.status='blocked';task.error=String(error);task.endedAt=new Date().toISOString();await this.store.put('tasks',taskId,task);throw error;}
    this.running.set(taskId,child);
    let buffer='',stderr='',writes=Promise.resolve(),lastProgress=Date.now(),closed=false,stopReason='',fatalReason='';
    let forceTimer:ReturnType<typeof setTimeout>|undefined,killTimer:ReturnType<typeof setTimeout>|undefined;
    let resolveSettled!:()=>void,rejectSettled!:(error:unknown)=>void;
    const done=new Promise<void>((resolve,reject)=>{resolveSettled=resolve;rejectSettled=reject;});
    void done.catch(()=>{});this.settled.set(taskId,done);
    const signal=(value:NodeJS.Signals)=>{
      if(closed)return;
      try{if(grouped&&child.pid)process.kill(-child.pid,value);else child.kill(value);}catch(error:any){if(error.code!=='ESRCH')stderr=String(error);}
    };
    const stop=(reason:string)=>{
      if(closed||forceTimer)return;
      stopReason=reason;signal('SIGTERM');
      forceTimer=setTimeout(()=>{
        signal('SIGKILL');
        killTimer=setTimeout(()=>{
          if(closed)return;
          const error=new Error('执行器在 SIGTERM/SIGKILL 后仍未确认退出；设备清理尚未开始');
          this.failures.set(taskId,error);rejectSettled(error);
        },this.options.killTimeoutMs??1000);
      },this.options.terminateTimeoutMs??4000);
    };
    this.stops.set(taskId,stop);
    const fail=(reason:string)=>{fatalReason||=reason;stop(reason);};
    const idleWatch=setInterval(()=>{if(Date.now()-lastProgress>(this.options.idleTimeoutMs??180000))fail('执行器超过空闲期限没有可见进展；已请求停止，请检查模型连接');},this.options.idlePollMs??10000);
    const record=(type:string,data:unknown)=>{writes=writes.then(async()=>{await this.store.event(taskId,type,data);const activity=workActivity(data);if(activity)await this.store.put('task-progress',taskId,activity);}).catch(()=>{fail('Executor event archive failed');});};
    const consume=(line:string)=>{try{const event=JSON.parse(line);if(event.item?.type!=='reasoning'){lastProgress=Date.now();const logged=structuredClone(event);if(logged.item?.type==='mcp_tool_call'&&['vela_context_contract','vela_context_knowledge','vela_context_route'].includes(logged.item.tool)&&logged.item.result)logged.item.result={omittedFromArchive:true,reason:'Live upstream contract/knowledge content is not copied into a persistent context cache'};record('host_event',logged);}}catch{record('host_protocol_error',{message:'Malformed executor event'});}};
    child.stdout?.setEncoding('utf8');
    child.stdout?.on('data',chunk=>{
      if(fatalReason)return;
      buffer+=chunk;if(Buffer.byteLength(buffer)>4*1024*1024){buffer='';fail('Executor event exceeded size limit');return;}
      let index:number;while((index=buffer.indexOf('\n'))>=0){consume(buffer.slice(0,index));buffer=buffer.slice(index+1);}
    });
    child.stderr?.on('data',chunk=>{stderr=(stderr+chunk.toString()).slice(-4000);});
    child.on('error',e=>{stderr=e.message;});
    child.stdin?.on('error',e=>{fail('Executor input failed: '+e.message);});
    // An exited parent can still have descendants holding its output pipes open.
    child.once('exit',()=>{stop('执行器进程已退出，正在结束其子进程');});
    const timeout=setTimeout(()=>{fail('Executor time budget exceeded');},this.options.taskTimeoutMs??30*60*1000);
    child.once('close',()=>{
      closed=true;clearTimeout(timeout);clearInterval(idleWatch);clearTimeout(forceTimer);clearTimeout(killTimer);
      if(buffer.trim()&&!fatalReason)consume(buffer);buffer='';this.running.delete(taskId);this.stops.delete(taskId);
      const finalize=async()=>{
        await writes;let cleanupError:unknown;
        try{await this.cleanup?.(taskId);}catch(error){cleanupError=error;}
        const current=await this.store.get<any>('tasks',taskId);
        if(current.status==='running'||cleanupError||fatalReason){
          current.status='blocked';current.error=[fatalReason,cleanupError?String(cleanupError):'',stderr,stopReason].filter(Boolean).join('; ')||'执行者退出但没有提交经过校验的结果';
          if(current.verdict!=='failed')current.verdict='blocked';current.endedAt=new Date().toISOString();
        }
        current.executorCleanup={status:cleanupError?'failed':'complete',...(cleanupError?{reason:String(cleanupError)}:{}),updatedAt:new Date().toISOString()};
        await this.store.put('tasks',taskId,current);
        if(cleanupError)throw cleanupError;
      };
      this.finalizers.set(taskId,finalize);
      void this.finalize(taskId).then(resolveSettled,rejectSettled).finally(()=>{this.settled.delete(taskId);});
    });
    child.stdin?.end(prompt+'\n\n'+taskBootstrap(task));return task;
  }
  private async finalize(taskId:string){
    try{await this.finalizers.get(taskId)?.();this.finalizers.delete(taskId);this.failures.delete(taskId);}
    catch(error){this.failures.set(taskId,error);throw error;}
  }
  async wait(taskId:string){await this.starting.get(taskId);if(this.external.has(taskId)){await this.external.wait(taskId);return;}await this.settled.get(taskId);if(this.failures.has(taskId))throw this.failures.get(taskId);}
  cancel(taskId:string){
    if(this.external.has(taskId))return this.external.cancel(taskId);
    const stop=this.stops.get(taskId);if(stop){stop('用户停止执行');return;}
    if(this.starting.has(taskId)){this.cancelled.add(taskId);return;}
    if(this.settled.has(taskId)||this.finalizers.has(taskId))return;
    throw new Error('任务未在运行');
  }
  close():Promise<void>{
    if(this.closing)return this.closing;this.stopAdmission();
    const closing=(async()=>{
      let externalFailure:unknown;try{await this.external.close();}catch(error){externalFailure=error;}
      const retry=[...this.finalizers.keys()].filter(key=>!this.settled.has(key));
      await Promise.allSettled([...this.starting.values()]);
      for(const stop of this.stops.values())stop('应用关闭，停止执行');
      await Promise.allSettled([...this.settled.values()]);
      await Promise.allSettled(retry.map(key=>this.finalize(key)));
      if(externalFailure||this.failures.size)throw new AggregateError([...(externalFailure?[externalFailure]:[]),...this.failures.values()],`执行器清理未完成：${[externalFailure,...this.failures.values()].filter(Boolean).map(String).join('; ')}`);
    })();
    this.closing=closing;void closing.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return closing;
  }
}
