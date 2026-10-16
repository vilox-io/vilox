import {DeviceBusyError,DeviceRecoveryRequiredError} from './errors.js';
import {matchDevice,type DeviceAllocator,type DeviceCriteria,type DeviceLeaseStore} from './allocator.js';
import type {Device} from './contracts.js';
import {id} from './identity.js';
import {persistDeviceLeaseIntent} from './session.js';

/** A reservation carries the actual native lease, never merely a selected device ID. */
export class DeviceReservation {
  private state:'reserved'|'claimed'|'released'='reserved';
  private closing?:Promise<void>;
  private cleanupError?:unknown;
  constructor(readonly device:Device,readonly sessionId:string,private releaseNative:()=>Promise<void>,private released:()=>void,readonly acquisitionScope?:'lease-only'){}
  get cleanupPending(){return this.state==='reserved'&&this.cleanupError!==undefined;}
  claim(deviceId:string){
    if(deviceId!==this.device.id||this.state!=='reserved')throw new Error('Device reservation identity or ownership changed');
    this.state='claimed';return{sessionId:this.sessionId,release:()=>this.release(),acquisitionScope:this.acquisitionScope};
  }
  async releaseUnclaimed(){if(this.state==='reserved')await this.release();}
  private release():Promise<void>{
    if(this.state==='released')return Promise.resolve();if(this.closing)return this.closing;
    const close=Promise.resolve().then(()=>this.releaseNative()).then(()=>{this.state='released';this.cleanupError=undefined;this.released();},error=>{this.cleanupError=error;throw error;});this.closing=close;
    void close.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return close;
  }
}
interface Ticket {
  store:DeviceLeaseStore;criteria:DeviceCriteria;sessionId:string;readyOnly:boolean;signal?:AbortSignal;
  controller:AbortController;transferCancelled:boolean;acquiring:boolean;cancelled?:{reason:unknown};conflicts:Map<string,unknown>;
  resolve:(lease:DeviceReservation)=>void;reject:(error:unknown)=>void;done:boolean;dispose:()=>void;
}
type ReservationOptions={signal?:AbortSignal;timeoutMs?:number;sessionId?:string;readyOnly?:boolean};

/** FIFO among matching local requests. A dispatched acquisition remains owned until it settles. */
export class DevicePool {
  private readonly held=new Map<string,DeviceReservation>();
  private readonly lastUsed=new Map<string,number>();
  private readonly waiting:Ticket[]=[];
  private readonly acquiring=new Map<string,Ticket>();
  private readonly acquisitions=new Set<Promise<void>>();
  private draining?:Promise<void>;
  private needsDrain=false;private closed=false;private sequence=0;
  constructor(private readonly allocator:DeviceAllocator){}
  get inventory(){return [...this.held.values()].map(lease=>({deviceId:lease.device.id,sessionId:lease.sessionId,cleanupPending:lease.cleanupPending}));}
  reserve(store:DeviceLeaseStore,criteria:DeviceCriteria,options:ReservationOptions={}):Promise<DeviceReservation>{
    return this.request(store,criteria,{...options,timeoutMs:options.timeoutMs??30000},false);
  }
  private request(store:DeviceLeaseStore,criteria:DeviceCriteria,options:ReservationOptions,transferCancelled:boolean):Promise<DeviceReservation>{
    if(this.closed)return Promise.reject(new Error('Device pool is closed'));
    return new Promise((resolve,reject)=>{
      const ticket:Ticket={store,criteria,sessionId:options.sessionId??id('session'),readyOnly:options.readyOnly!==false,signal:options.signal,controller:new AbortController(),transferCancelled,acquiring:false,conflicts:new Map(),resolve,reject,done:false,dispose:()=>{}};
      const abort=()=>this.cancel(ticket,options.signal?.reason??new Error('Device allocation cancelled'));
      const timer=options.timeoutMs===undefined?undefined:setTimeout(()=>this.cancel(ticket,new DeviceBusyError('Device allocation deadline reached')),options.timeoutMs);
      ticket.dispose=()=>{clearTimeout(timer);options.signal?.removeEventListener('abort',abort);};
      options.signal?.addEventListener('abort',abort,{once:true});this.waiting.push(ticket);
      if(options.signal?.aborted)abort();void this.drain();
    });
  }
  private reject(ticket:Ticket,error:unknown){if(ticket.done)return;ticket.done=true;ticket.dispose();ticket.reject(error);}
  private cancellation(ticket:Ticket){return ticket.cancelled;}
  private cancel(ticket:Ticket,reason:unknown){
    if(ticket.done||ticket.cancelled)return;
    ticket.cancelled={reason};ticket.dispose();ticket.controller.abort(reason);
    // The underlying acquire may ignore abort or already have a native lease.
    if(!ticket.acquiring)this.reject(ticket,reason);
  }
  asAllocator():DeviceAllocator{
    return{acquisitionScope:this.allocator.acquisitionScope,list:()=>this.allocator.list(),open:(device,ownership)=>this.allocator.open(device,ownership),acquire:async(store,deviceId,sessionId,signal)=>{
      // DeviceSession owns cancellation and release after the actual lease arrives.
      // Its allocation budget already supplies the deadline through signal.
      const reservation=await this.request(store,{id:deviceId},{sessionId,signal,readyOnly:false},true);return reservation.claim(deviceId).release;
    }};
  }
  close(){this.closed=true;for(const ticket of this.waiting)this.cancel(ticket,new Error('Device pool is closing'));}
  async closeReservations(){
    while(this.draining||this.acquisitions.size){if(this.draining)await this.draining;await Promise.allSettled([...this.acquisitions]);}
    const results=await Promise.allSettled([...this.held.values()].map(lease=>lease.releaseUnclaimed())),errors=results.filter((result):result is PromiseRejectedResult=>result.status==='rejected').map(result=>result.reason);
    if(errors.length)throw new AggregateError(errors,'Unclaimed device reservations could not be released');
  }
  async retryCleanup(sessionId:string){
    const reservation=[...this.held.values()].find(lease=>lease.sessionId===sessionId&&lease.cleanupPending);
    if(!reservation)throw new Error('No failed unclaimed reservation with this identity');
    await reservation.releaseUnclaimed();return{id:sessionId,released:true};
  }
  private drain():Promise<void>{
    if(this.draining){this.needsDrain=true;return this.draining;}
    for(let i=this.waiting.length-1;i>=0;i--)if(this.waiting[i]!.done)this.waiting.splice(i,1);
    if(this.closed||!this.waiting.length)return Promise.resolve();
    const draining=this.drainNow();this.draining=draining;
    void draining.finally(()=>{this.draining=undefined;for(let i=this.waiting.length-1;i>=0;i--)if(this.waiting[i]!.done)this.waiting.splice(i,1);if(this.needsDrain){this.needsDrain=false;queueMicrotask(()=>{void this.drain();});}}).catch(()=>{});
    return draining;
  }
  private async drainNow(){
    try{
      const devices=await this.allocator.list();
      for(const ticket of this.waiting){
        if(ticket.done||ticket.acquiring)continue;
        const candidates=devices.filter(device=>matchDevice(device,ticket.criteria)&&(ticket.readyOnly?device.status==='device':['device','driver_unavailable'].includes(device.status))).sort((a,b)=>(this.lastUsed.get(a.id)??0)-(this.lastUsed.get(b.id)??0)||a.id.localeCompare(b.id));
        if(!candidates.length){this.reject(ticket,new Error('No ready device matches the requested criteria'));continue;}
        const available=candidates.find(device=>!this.held.has(device.id)&&!this.acquiring.has(device.id)&&!ticket.conflicts.has(device.id));
        if(available){
          // Admit ownership synchronously, before any persistence/native await.
          // Slow acquisition on one device cannot serialize unrelated devices.
          ticket.acquiring=true;this.acquiring.set(available.id,ticket);
          const operation=this.acquire(ticket,available);this.acquisitions.add(operation);
          void operation.finally(()=>{this.acquisitions.delete(operation);this.acquiring.delete(available.id);ticket.acquiring=false;void this.drain();}).catch(()=>{});
        }else if(!candidates.some(device=>!ticket.conflicts.has(device.id)&&(this.held.has(device.id)||this.acquiring.has(device.id)))){
          // External conflicts have no local release notification; never poll them.
          this.reject(ticket,[...ticket.conflicts.values()].at(-1)??new DeviceBusyError('Matching devices are unavailable outside this pool'));
        }
      }
    }catch(error){for(const ticket of this.waiting)if(!ticket.acquiring)this.reject(ticket,error);}
  }
  private async acquire(ticket:Ticket,device:Device){
    try{
      if(this.allocator.acquisitionScope==='lease-only')await persistDeviceLeaseIntent(ticket.store,device,ticket.sessionId);
      if(ticket.cancelled){this.reject(ticket,ticket.cancelled.reason);return;}
      const release=await this.allocator.acquire(ticket.store,device.id,ticket.sessionId,ticket.controller.signal);
      const reservation=new DeviceReservation(device,ticket.sessionId,release,()=>{this.held.delete(device.id);void this.drain();},this.allocator.acquisitionScope);this.held.set(device.id,reservation);
      const cancellation=this.cancellation(ticket);
      if(cancellation||this.closed||ticket.signal?.aborted){
        if(ticket.transferCancelled&&ticket.signal?.aborted){ticket.done=true;ticket.dispose();ticket.resolve(reservation);return;}
        try{await reservation.releaseUnclaimed();}
        catch(cleanup){throw Object.assign(new AggregateError([cancellation?.reason,cleanup].filter(Boolean),'Cancelled device reservation cleanup failed'),{code:'RECOVERY_REQUIRED',diagnostic:{reservationId:reservation.sessionId,deviceId:device.id}});}
        this.reject(ticket,cancellation?.reason??new Error('Device pool closed'));return;
      }
      this.lastUsed.set(device.id,++this.sequence);ticket.done=true;ticket.dispose();ticket.resolve(reservation);
    }catch(error){
      if(!ticket.cancelled&&(error instanceof DeviceBusyError||error instanceof DeviceRecoveryRequiredError))ticket.conflicts.set(device.id,error);
      else this.reject(ticket,error);
    }
  }
}
