import type {DeviceOwnership} from './native-process.js';
import type {DeviceReservation} from './pool.js';
import {id} from './identity.js';
import {ActionRejectedError} from './errors.js';
import type {Device} from './contracts.js';
import type {Driver} from './driver.js';
import type {DeviceFrameSource} from './frames.js';
import type {DeviceAllocator,DeviceLeaseStore} from './allocator.js';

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
  private readonly quiescence=new Map<string,()=>void>();
  private admitted=0;
  private tracked?:Driver;
  private constructor(readonly driver:Driver,private readonly release:()=>Promise<void>,private readonly store:DeviceLeaseStore,readonly id:string,private readonly nativeProcesses:Map<string,()=>Promise<void>>){
    this.resources.set('driver',async()=>{await driver.close?.();});
  }
  static async acquire(allocator:DeviceAllocator,store:DeviceLeaseStore,device:Device,options:{signal?:AbortSignal;reservation?:DeviceReservation}={}){
    const claim=options.reservation?.claim(device.id);
    const sessionId=claim?.sessionId??id('session'),release=claim?.release??await allocator.acquire(store,device.id,sessionId,options.signal);
    if(options.signal?.aborted){await release();throw options.signal.reason;}
    let session:DeviceSession|undefined;const nativeProcesses=new Map<string,()=>Promise<void>>();
    try{session=new DeviceSession(allocator.open(device,{store,sessionId,deviceId:device.id,retainProcess:async(reference,cleanup)=>{nativeProcesses.set(reference,cleanup);if(!session)throw new Error('Device owner is not initialized');await session.persist();},retainResource:async(name,cleanup,reference)=>{if(!session)throw new Error('Device owner is not initialized');await session.addCleanup(name,cleanup,reference);},schedule:operation=>{if(!session)throw new Error('Device owner is not initialized');return session.queue.run(operation);}}),release,store,sessionId,nativeProcesses);await session.persist();return session;}
    catch(error){if(session)await session.close();else await release();throw error;}
  }
  get ownership():DeviceOwnership{return{store:this.store,sessionId:this.id,deviceId:this.driver.device.id,retainProcess:async(reference,cleanup)=>{this.nativeProcesses.set(reference,cleanup);await this.persist();}};}
  get pendingWork(){return this.admitted;}
  /** Root calls are queued; the native method keeps its original receiver so nested calls do not queue recursively. */
  get trackedDriver():Driver{return this.tracked??=new Proxy(this.driver,{get:(target,key)=>{
    const value=Reflect.get(target,key);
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
  private persist(){return this.store.put('device-sessions',this.id,{id:this.id,device:this.driver.device,ownerPid:process.pid,resources:[...[...this.resources.keys()].map(name=>({name,reference:this.references.get(name)})),...[...this.nativeProcesses.keys()].map(reference=>({name:'native-process',reference}))],updatedAt:new Date().toISOString()});}
  async addCleanup(name:string,cleanup:()=>Promise<void>,reference?:string,quiesce?:()=>void){
    if(this.resources.has(name))throw new Error(`Resource already owned: ${name}`);
    this.resources.set(name,cleanup);if(quiesce)this.quiescence.set(name,quiesce);if(reference)this.references.set(name,reference);await this.persist();
  }
  close(options:{timeoutMs?:number}={}){
    for(const quiesce of this.quiescence.values())quiesce();
    const closing=this.queue.close(async()=>{
      const errors:unknown[]=[];
      for(const [name,cleanup] of [...this.resources].reverse()){
        try{await cleanup();this.resources.delete(name);this.quiescence.delete(name);await this.persist();}catch(error){errors.push(error);}
      }
      for(const [reference,cleanup] of this.nativeProcesses)try{await cleanup();this.nativeProcesses.delete(reference);await this.persist();}catch(error){errors.push(error);}
      if(errors.length)throw new AggregateError(errors,'Device session cleanup incomplete; lease retained: '+errors.map(error=>error instanceof Error?error.message:String(error)).join('; '),{cause:errors[0]});
      await this.persist();
      await this.release();
    });
    const timeoutMs=options.timeoutMs??30000;
    return new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(Object.assign(new Error(`Device cleanup exceeded ${timeoutMs} ms; ownership retained until native work and cleanup settle`),{code:'CLEANUP_TIMEOUT'})),timeoutMs);closing.then(()=>{clearTimeout(timer);resolve();},error=>{clearTimeout(timer);reject(error);});});
  }
}
