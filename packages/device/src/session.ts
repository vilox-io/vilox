import type {DeviceOwnership} from './native-process.js';
import type {DeviceReservation} from './pool.js';
import {id} from './identity.js';
import {ActionRejectedError} from './errors.js';
import type {Device} from './contracts.js';
import type {Driver,AndroidTransport} from './driver.js';
import type {DeviceFrameSource} from './frames.js';
import type {DeviceAllocator,DeviceLeaseStore} from './allocator.js';

/** Before a native lease can exist, record that this scope has opened no driver. */
export function persistDeviceLeaseIntent(store:DeviceLeaseStore,device:Device,sessionId:string){
  return store.put('device-sessions',sessionId,{id:sessionId,device,ownerPid:process.pid,leaseOnly:true,resources:[],updatedAt:new Date().toISOString()});
}

/** One device owner serializes whole operations, including their observations. */
export class SessionQueue {
  private tail: Promise<void> = Promise.resolve();
  private closing?: Promise<void>;
  private state: 'open' | 'closing' | 'cleanup_failed' | 'closed' = 'open';

  run<T>(operation: () => Promise<T>): Promise<T> {
    if (this.state !== 'open') return Promise.reject(new ActionRejectedError(`Device session is ${this.state}`));
    const result = this.tail.then(operation);
    this.tail = result.then(() => {}, () => {});
    return result;
  }

  close(cleanup: () => Promise<void>): Promise<void> {
    if (this.state === 'closed') return Promise.resolve();
    if (this.closing) return this.closing;
    this.state = 'closing';
    const result = this.tail.then(cleanup).then(() => { this.state = 'closed'; }, error => {
      this.state = 'cleanup_failed';
      throw error;
    });
    this.closing = result;
    void result.then(() => { this.closing = undefined; }, () => { this.closing = undefined; });
    return result;
  }
}


/** Owns a driver and its dependent resources until every cleanup is confirmed. */
export class DeviceSession {
  private readonly queue=new SessionQueue();
  private readonly resources=new Map<string,()=>Promise<void>>();
  private readonly references=new Map<string,string>();
  private readonly parents=new Map<string,'driver'>();
  private readonly quiescence=new Map<string,()=>void>();
  private admitted=0;
  private tracked?:Driver;
  private trackedTransport?:AndroidTransport;
  private activeDriver?:Driver;
  private persistence:Promise<void>=Promise.resolve();
  private constructor(readonly device:Device,private readonly release:()=>Promise<void>,private readonly store:DeviceLeaseStore,readonly id:string,private readonly nativeProcesses:Map<string,()=>Promise<void>>,private readonly leaseOnly:boolean){}
  get driver():Driver {if(!this.activeDriver)throw new ActionRejectedError('Device session acquisition has not opened a driver');return this.activeDriver;}
  static async acquire(allocator:DeviceAllocator,store:DeviceLeaseStore,device:Device,options:{signal?:AbortSignal;reservation?:DeviceReservation;onCleanupFailure?:(session:DeviceSession,error:unknown)=>void|Promise<void>}={}){
    const claim=options.reservation?.claim(device.id);
    const sessionId=claim?.sessionId??id('session');
    const leaseOnly=(claim?claim.acquisitionScope:allocator.acquisitionScope)==='lease-only';
    if(!claim){options.signal?.throwIfAborted();if(leaseOnly)await persistDeviceLeaseIntent(store,device,sessionId);options.signal?.throwIfAborted();}
    const release=claim?.release??await allocator.acquire(store,device.id,sessionId,options.signal);
    // A late lease is already a resource, even if cancellation forbids opening a driver.
    const nativeProcesses=new Map<string,()=>Promise<void>>(),session=new DeviceSession(device,release,store,sessionId,nativeProcesses,leaseOnly);
    try{
      await session.persist();options.signal?.throwIfAborted();
      session.activeDriver=allocator.open(device,{store,sessionId,deviceId:device.id,retainProcess:async(reference,cleanup)=>{nativeProcesses.set(reference,cleanup);await session.persist();},retainResource:async(name,cleanup,reference,parent)=>session.addCleanup(name,cleanup,reference,undefined,parent),schedule:operation=>session.queue.run(operation)});
      session.resources.set('driver',async()=>{await session.activeDriver?.close?.();});
      await session.persist();await session.activeDriver.initializeOwnership?.();return session;
    }catch(error){
      try{await session.close();}catch(cleanup){await options.onCleanupFailure?.(session,cleanup);throw new AggregateError([error,cleanup],'Device acquisition failed and cleanup remains pending');}
      throw error;
    }
  }
  get ownership():DeviceOwnership{return{store:this.store,sessionId:this.id,deviceId:this.device.id,retainProcess:async(reference,cleanup)=>{this.nativeProcesses.set(reference,cleanup);await this.persist();}};}
  get pendingWork(){return this.admitted;}
  /** Root calls are queued; the native method keeps its original receiver so nested calls do not queue recursively. */
  get trackedDriver():Driver{return this.tracked??=new Proxy(this.driver,{get:(target,key)=>{
    const value=Reflect.get(target,key);
    if(key==='platformTransport'&&target.platformTransport){const port=target.platformTransport;return this.trackedTransport??={platform:port.platform,adb:(args,timeout)=>this.run(()=>port.adb(args,timeout)),shell:(args,timeout)=>this.run(()=>port.shell(args,timeout))};}
    if(key==='createRecording'&&typeof value==='function')return(sink:import('./contracts.js').CaptureSink,runId:string)=>{
      const recording:import('./recording.js').Recording=Reflect.apply(value,target,[sink,runId]);let registered=false;
      return{start:()=>this.run(async()=>{if(!registered){await this.addCleanup('recording:'+runId,async()=>{await recording.stop();},runId,()=>recording.quiesce());registered=true;}await recording.start();}),quiesce:()=>recording.quiesce(),stop:()=>{recording.quiesce();return this.run(()=>recording.stop());}};
    };
    if(key==='openFrameSource'&&typeof value==='function')return()=>this.run(async()=>{
      const source:DeviceFrameSource=await Reflect.apply(value,target,[]);
      return{
        deviceId:source.deviceId,source:source.source,mode:source.mode,
        latest:()=>source.latest(),
        next:(request)=>this.run(()=>source.next(request)),
        ...(source.droppedFrames?{droppedFrames:()=>source.droppedFrames!()}:{}),
        ...(source.captureFresh?{captureFresh:(request?:Parameters<NonNullable<DeviceFrameSource['captureFresh']>>[0])=>this.run(()=>source.captureFresh!(request))}:{}),
        close:()=>this.run(()=>source.close()),
      } satisfies DeviceFrameSource;
    });
    return typeof value==='function'?(...args:unknown[])=>this.run(async()=>Reflect.apply(value,target,args)):value;
  }});}
  run<T>(operation:()=>Promise<T>){this.admitted++;return this.queue.run(operation).finally(()=>{this.admitted--;});}
  private persist(){
    const write=this.persistence.then(()=>this.store.put('device-sessions',this.id,{id:this.id,device:this.device,ownerPid:process.pid,leaseOnly:this.leaseOnly,resources:[...[...this.resources.keys()].map(name=>({name,reference:this.references.get(name),parent:this.parents.get(name)})),...[...this.nativeProcesses.keys()].map(reference=>({name:'native-process',reference}))],updatedAt:new Date().toISOString()}));
    this.persistence=write.catch(()=>{});return write;
  }
  async addCleanup(name:string,cleanup:()=>Promise<void>,reference?:string,quiesce?:()=>void,parent?:'driver'){
    if(this.resources.has(name))throw new Error(`Resource already owned: ${name}`);
    this.resources.set(name,cleanup);if(parent)this.parents.set(name,parent);if(quiesce)this.quiescence.set(name,quiesce);if(reference)this.references.set(name,reference);await this.persist();
  }
  close(options:{timeoutMs?:number}={}){
    for(const quiesce of this.quiescence.values())quiesce();
    const closing=this.queue.close(async()=>{
      const errors:unknown[]=[];
      const ordered=[...this.resources].reverse().sort(([a],[b])=>{const rank=(name:string)=>this.parents.has(name)?2:name==='driver'?1:0;return rank(a)-rank(b);});
      for(const [name,cleanup] of ordered){
        if(this.parents.get(name)==='driver'&&this.resources.has('driver'))continue;
        try{await cleanup();this.resources.delete(name);this.parents.delete(name);this.quiescence.delete(name);await this.persist();}catch(error){errors.push(error);}
      }
      for(const [reference,cleanup] of this.nativeProcesses)try{await cleanup();this.nativeProcesses.delete(reference);await this.persist();}catch(error){errors.push(error);}
      if(!errors.length&&(this.resources.size||this.nativeProcesses.size))errors.push(new Error('Resources were registered during cleanup; retry is required'));
      if(errors.length)throw new AggregateError(errors,'Device session cleanup incomplete; lease retained: '+errors.map(error=>error instanceof Error?error.message:String(error)).join('; '),{cause:errors[0]});
      await this.persist();
      await this.release();
    });
    const timeoutMs=options.timeoutMs??30000;
    return new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(Object.assign(new Error(`Device cleanup exceeded ${timeoutMs} ms; ownership retained until native work and cleanup settle`),{code:'CLEANUP_TIMEOUT'})),timeoutMs);closing.then(()=>{clearTimeout(timer);resolve();},error=>{clearTimeout(timer);reject(error);});});
  }
}
