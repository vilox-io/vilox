import {DeviceBusyError,DeviceRecoveryRequiredError} from './errors.js';
import {matchDevice,type DeviceAllocator,type DeviceCriteria,type DeviceLeaseStore} from './allocator.js';
import type {Device} from './contracts.js';
import {id} from './identity.js';

/** A reservation carries the actual native lease, never merely a selected device ID. */
export class DeviceReservation {
  private state:'reserved'|'claimed'|'released'='reserved';
  private closing?:Promise<void>;
  constructor(readonly device:Device,readonly sessionId:string,private releaseNative:()=>Promise<void>,private released:()=>void){}
  claim(deviceId:string){
    if(deviceId!==this.device.id||this.state!=='reserved')throw new Error('Device reservation identity or ownership changed');
    this.state='claimed';return{sessionId:this.sessionId,release:()=>this.release()};
  }
  async releaseUnclaimed(){if(this.state==='reserved')await this.release();}
  private release():Promise<void>{
    if(this.state==='released')return Promise.resolve();if(this.closing)return this.closing;
    const close=this.releaseNative().then(()=>{this.state='released';this.released();});this.closing=close;
    void close.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return close;
  }
}
interface Ticket {store:DeviceLeaseStore;criteria:DeviceCriteria;sessionId:string;readyOnly:boolean;signal?:AbortSignal;resolve:(lease:DeviceReservation)=>void;reject:(error:unknown)=>void;done:boolean;dispose:()=>void}

/** FIFO among matching local requests; other platforms need not wait behind a busy device. */
export class DevicePool {
  private readonly held=new Map<string,DeviceReservation>();
  private readonly lastUsed=new Map<string,number>();
  private readonly waiting:Ticket[]=[];
  private draining=false;private needsDrain=false;private closed=false;private sequence=0;
  constructor(private readonly allocator:DeviceAllocator){}
  get inventory(){return [...this.held.values()].map(lease=>({deviceId:lease.device.id,sessionId:lease.sessionId}));}
  reserve(store:DeviceLeaseStore,criteria:DeviceCriteria,options:{signal?:AbortSignal;timeoutMs?:number;sessionId?:string;readyOnly?:boolean}={}):Promise<DeviceReservation>{
    if(this.closed)return Promise.reject(new Error('Device pool is closed'));
    return new Promise((resolve,reject)=>{
      const ticket:Ticket={store,criteria,sessionId:options.sessionId??id('session'),readyOnly:options.readyOnly!==false,signal:options.signal,resolve,reject,done:false,dispose:()=>{}};
      const finish=(error:unknown)=>{if(ticket.done)return;ticket.done=true;ticket.dispose();reject(error);};
      const abort=()=>finish(options.signal?.reason??new Error('Device allocation cancelled'));
      const timer=setTimeout(()=>finish(new DeviceBusyError('Device allocation deadline reached')),options.timeoutMs??30000);
      ticket.dispose=()=>{clearTimeout(timer);options.signal?.removeEventListener('abort',abort);};
      options.signal?.addEventListener('abort',abort,{once:true});this.waiting.push(ticket);
      if(options.signal?.aborted)abort();void this.drain();
    });
  }
  asAllocator():DeviceAllocator{
    return{list:()=>this.allocator.list(),open:(device,ownership)=>this.allocator.open(device,ownership),acquire:async(store,deviceId,sessionId,signal)=>{
      const reservation=await this.reserve(store,{id:deviceId},{sessionId,signal,readyOnly:false});return reservation.claim(deviceId).release;
    }};
  }
  close(){this.closed=true;for(const ticket of this.waiting)if(!ticket.done){ticket.done=true;ticket.dispose();ticket.reject(new Error('Device pool is closing'));}this.waiting.length=0;}
  async closeReservations(){const results=await Promise.allSettled([...this.held.values()].map(lease=>lease.releaseUnclaimed()));const errors=results.filter((result):result is PromiseRejectedResult=>result.status==='rejected').map(result=>result.reason);if(errors.length)throw new AggregateError(errors,'Unclaimed device reservations could not be released');}
  private async drain(){
    if(this.closed||!this.waiting.some(ticket=>!ticket.done))return;if(this.draining){this.needsDrain=true;return;}this.draining=true;
    try{
      const devices=await this.allocator.list();
      for(const ticket of this.waiting){
        if(ticket.done)continue;
        const candidates=devices.filter(device=>matchDevice(device,ticket.criteria)&&(ticket.readyOnly?device.status==='device':['device','driver_unavailable'].includes(device.status))).sort((a,b)=>(this.lastUsed.get(a.id)??0)-(this.lastUsed.get(b.id)??0)||a.id.localeCompare(b.id));
        if(!candidates.length){ticket.done=true;ticket.dispose();ticket.reject(new Error('No ready device matches the requested criteria'));continue;}
        let conflict:unknown,locallyBusy=false;
        for(const device of candidates){
          if(ticket.done)break;
          if(this.held.has(device.id)){locallyBusy=true;continue;}
          try{
            const release=await this.allocator.acquire(ticket.store,device.id,ticket.sessionId,ticket.signal);
            const reservation=new DeviceReservation(device,ticket.sessionId,release,()=>{this.held.delete(device.id);void this.drain();});
            this.held.set(device.id,reservation);
            if(ticket.done||this.closed||ticket.signal?.aborted){await reservation.releaseUnclaimed();if(!ticket.done){ticket.done=true;ticket.dispose();ticket.reject(ticket.signal?.reason??new Error('Device pool closed'));}break;}
            this.held.set(device.id,reservation);this.lastUsed.set(device.id,++this.sequence);ticket.done=true;ticket.dispose();ticket.resolve(reservation);break;
          }catch(error){
            conflict=error;
            if(!(error instanceof DeviceBusyError)&&!(error instanceof DeviceRecoveryRequiredError)){ticket.done=true;ticket.dispose();ticket.reject(error);break;}
          }
        }
        // Only leases owned here have a release signal to wait for. External owners stay explicit.
        if(!ticket.done&&!locallyBusy){ticket.done=true;ticket.dispose();ticket.reject(conflict??new DeviceBusyError('Matching devices are unavailable outside this pool'));}
      }
    }catch(error){for(const ticket of this.waiting)if(!ticket.done){ticket.done=true;ticket.dispose();ticket.reject(error);}}
    finally{this.draining=false;for(let i=this.waiting.length-1;i>=0;i--)if(this.waiting[i]!.done)this.waiting.splice(i,1);if(this.needsDrain){this.needsDrain=false;queueMicrotask(()=>{void this.drain();});}}
  }
}
