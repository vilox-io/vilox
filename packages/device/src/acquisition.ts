import type {DeviceAllocator,DeviceLeaseStore} from './allocator.js';
import type {Device} from './contracts.js';
import {DeviceSession} from './session.js';
import type {DeviceReservation} from './pool.js';

/** Owns acquisition through its actual completion, even when callers stop waiting. */
export class OwnedDeviceAcquisition {
  readonly result:Promise<DeviceSession>;
  session?:DeviceSession;
  settled=false;
  cleanupCompletion?:Promise<void>;
  private cleanupOptions?:{timeoutMs:number;onCleanupFailure?:(session:DeviceSession,error:unknown)=>void|Promise<void>};
  constructor(allocator:DeviceAllocator,store:DeviceLeaseStore,device:Device,options:{signal?:AbortSignal;reservation?:DeviceReservation}={}){
    this.result=DeviceSession.acquire(allocator,store,device,{...options,onCleanupFailure:async(session,error)=>{this.session=session;if(this.cleanupOptions)await this.cleanupOptions.onCleanupFailure?.(session,error);}}).then(session=>{this.session=session;return session;}).finally(()=>{this.settled=true;});
    void this.result.catch(()=>{});
  }
  private async cleanup(){
    if(!this.session||!this.cleanupOptions)return;
    const session=this.session,options=this.cleanupOptions;
    try{await session.close({timeoutMs:options.timeoutMs});}
    catch(error){await options.onCleanupFailure?.(session,error);throw error;}
  }
  close(options:{timeoutMs:number;onCleanupFailure?:(session:DeviceSession,error:unknown)=>void|Promise<void>}):Promise<void>{
    this.cleanupOptions=options;
    if(!this.cleanupCompletion){
      const completion=this.result.then(()=>this.cleanup(),()=>this.cleanup());
      this.cleanupCompletion=completion;
      // Keep the original promise for lifecycle owners; a failed close allows a real retry.
      void completion.catch(()=>{if(this.cleanupCompletion===completion)this.cleanupCompletion=undefined;});
    }
    const completion=this.cleanupCompletion;
    if(this.settled)return completion;
    return new Promise<void>((resolve,reject)=>{
      const timer=setTimeout(()=>reject(Object.assign(new Error('Device acquisition remains pending; ownership retained'),{code:'CLEANUP_PENDING'})),options.timeoutMs);
      completion.then(()=>{clearTimeout(timer);resolve();},error=>{clearTimeout(timer);reject(error);});
    });
  }
}
