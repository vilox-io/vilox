import {EventEmitter} from 'node:events';

interface McpLifecycleOptions {
  closeTransport:()=>Promise<void>;
  closeOwned:()=>Promise<void>;
  onSettled?:()=>void;
  // Event sources are injectable so lifecycle races can be tested without signalling the test runner.
  stdin?:EventEmitter & {readableEnded?:boolean;destroyed?:boolean};
  signals?:EventEmitter;
  onError?:(error:unknown)=>void;
}

/** Owns MCP admission and shutdown, not the lifecycle of an attached workspace service. */
export class McpLifecycle {
  private stopping=false;
  private settled=false;
  private transportClosed=false;
  private closing:Promise<void>|undefined;
  private reported:Promise<void>|undefined;
  private readonly startups=new Set<Promise<unknown>>();
  private readonly calls=new Set<Promise<unknown>>();
  private readonly stdin:EventEmitter & {readableEnded?:boolean;destroyed?:boolean};
  private readonly signals:EventEmitter;
  constructor(private readonly options:McpLifecycleOptions){
    this.stdin=options.stdin??process.stdin;this.signals=options.signals??process;
    this.stdin.on('end',this.requestClose);this.stdin.on('close',this.requestClose);
    this.signals.on('SIGINT',this.requestClose);this.signals.on('SIGTERM',this.requestClose);
    if(this.stdin.readableEnded||this.stdin.destroyed)queueMicrotask(this.requestClose);
  }
  get isStopping(){return this.stopping;}
  assertOpen(){if(this.stopping)throw new Error('MCP shutdown in progress');}
  private track<T>(operation:()=>Promise<T>,pending:Set<Promise<unknown>>):Promise<T>{
    this.assertOpen();
    const attempt=Promise.resolve().then(()=>{this.assertOpen();return operation();});
    pending.add(attempt);
    void attempt.then(()=>pending.delete(attempt),()=>pending.delete(attempt));
    return attempt;
  }
  start<T>(operation:()=>Promise<T>){return this.track(operation,this.startups);}
  run<T>(operation:()=>Promise<T>){return this.track(operation,this.calls);}
  readonly requestClose=()=>{
    const attempt=this.close();
    if(this.reported===attempt)return;
    this.reported=attempt;
    void attempt.catch(error=>{
      if(this.options.onError)this.options.onError(error);
      else{console.error('MCP shutdown incomplete:',error);process.exitCode=1;}
    });
  };
  close():Promise<void>{
    if(this.closing)return this.closing;
    if(this.settled)return Promise.resolve();
    this.stopping=true;
    // Defer the attempt until closing is assigned: transport.close() may synchronously notify onclose.
    const attempt=Promise.resolve().then(async()=>{
      // Startup errors still reach their callers. Settlement here prevents late backend/transport creation.
      await Promise.allSettled([...this.startups]);
      if(!this.transportClosed){await this.options.closeTransport();this.transportClosed=true;}
      // Keep the existing backend's request drain, lease retention and retry semantics authoritative.
      await this.options.closeOwned();
      await Promise.allSettled([...this.calls]);
      this.options.onSettled?.();
      this.stdin.off('end',this.requestClose);this.stdin.off('close',this.requestClose);
      this.signals.off('SIGINT',this.requestClose);this.signals.off('SIGTERM',this.requestClose);
      this.settled=true;
    });
    this.closing=attempt;
    void attempt.then(()=>{if(this.closing===attempt)this.closing=undefined;},()=>{if(this.closing===attempt)this.closing=undefined;});
    return attempt;
  }
}
