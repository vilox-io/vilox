import { AndroidDriver, DeviceLock } from '@vela/device/integration';
import { hostname } from 'node:os';
import { z } from 'zod';
import { Store, id } from './store.js';
import type { Device } from './contracts.js';

export interface ProxyTransport {
  adb(args:string[]):Promise<Buffer>;
  shell(args:string[]):Promise<Buffer>;
}
interface LeaseRecord {
  id:string; deviceId:string; runId:string; previous:string; installed:string;
  remote:string; target:string; state:'prepared'|'attached'|'restored'|'conflict';
  ownerPid?:number; ownerHost?:string;
}
export class ProxyEvidenceError extends Error {
  constructor(message:string,options?:ErrorOptions){super(message,options);this.name='ProxyEvidenceError';}
}

function recoveryRecord(value:unknown,leaseId:string,deviceId:string){
 const port=z.string().regex(/^tcp:[1-9]\d{0,4}$/).refine(value=>Number(value.slice(4))<=65535);
 const record=z.object({id:z.literal(leaseId),deviceId:z.literal(deviceId),runId:z.string().regex(/^[a-zA-Z0-9_.-]+$/),previous:z.string(),installed:z.string(),remote:port,target:port,state:z.enum(['prepared','attached','restored','conflict']),ownerPid:z.number().int().positive(),ownerHost:z.literal(hostname())}).parse(value);
 if(record.installed!==`127.0.0.1:${record.remote.slice(4)}`)throw new Error('Proxy lease route identity is invalid');
 return record;
}
export async function proxyRecoveryStatus(store:Store,deviceId:string){
 return (await store.list<LeaseRecord>('proxy-leases')).filter(r=>r.deviceId===deviceId&&r.state!=='restored').map(r=>{
  let canRecover=false,reason='缺少可靠的本机所有权记录，需要人工核对';
  try{
   const record=recoveryRecord(r,r.id,deviceId);
   reason='所属进程仍在运行，不能接管';
   try{process.kill(record.ownerPid,0);}catch(error:any){
    if(error.code==='ESRCH'){canRecover=true;reason='所属进程已退出，可尝试恢复原代理';}
    else reason='无法确认所属进程已退出';
   }
  }catch{}
  return{id:r.id,runId:r.runId,state:r.state,canRecover,reason};
 });
}

/** A reversible route, never evidence that the tested App used it. */
export class AndroidProxyLease {
  private record?:LeaseRecord;
  constructor(private store:Store,private device:Device,private transport:ProxyTransport=new AndroidDriver(device)){}
  /** Explicit recovery only: acquire the shared device lock and never take over a live owner. */
  static async recover(store:Store,device:Device,leaseId:string,transport?:ProxyTransport){
    if(device.platform!=='android')throw new Error('Proxy recovery requires Android');
    const lock=new DeviceLock();await lock.acquire(store,device.id);
    try{
      const record=recoveryRecord(await store.get('proxy-leases',leaseId),leaseId,device.id);
      if(record.state==='restored')return record;
      let dead=false;try{process.kill(record.ownerPid,0);}catch(error:any){dead=error.code==='ESRCH';}
      if(!dead)throw new Error('Proxy lease owner is still alive or cannot be verified dead');
      const lease=new AndroidProxyLease(store,device,transport);lease.record=record;
      await lease.restore();
      return await store.get<LeaseRecord>('proxy-leases',leaseId);
    }finally{await lock.release();}
  }
  private async current(){return (await this.transport.shell(['settings','get','global','http_proxy'])).toString().trim();}
  async attach(runId:string,proxy:string){
    if(this.record)throw new Error('Proxy lease already acquired');
    if(this.device.platform!=='android')throw new Error('Automatic proxy routing currently requires Android');
    const match=/^127\.0\.0\.1:(\d+)$/.exec(proxy);
    if(!match||Number(match[1])<1||Number(match[1])>65535)throw new Error('Proxy must be an owned loopback listener');
    const previous=await this.current();
    const target=`tcp:${match[1]}`;
    // Let adb allocate an unused device port; never replace an existing reverse mapping.
    const port=(await this.transport.adb(['reverse','tcp:0',target])).toString().trim();
    if(!/^\d+$/.test(port)||Number(port)<1||Number(port)>65535)throw new Error('ADB did not return an allocated reverse port');
    const record:LeaseRecord={id:id('proxy'),deviceId:this.device.id,runId,previous,installed:`127.0.0.1:${port}`,remote:`tcp:${port}`,target,state:'prepared',ownerPid:process.pid,ownerHost:hostname()};
    this.record=record;
    try{
      await this.store.put('proxy-leases',record.id,record);
      if(await this.current()!==previous)throw new Error('Device proxy changed during preparation');
      await this.transport.shell(['settings','put','global','http_proxy',record.installed]);
      if(await this.current()!==record.installed)throw new Error('Device proxy readback differs from requested route');
      record.state='attached';await this.store.put('proxy-leases',record.id,record);
      await this.store.event(runId,'proxy_attached',{leaseId:record.id,deviceId:this.device.id,proxy:record.installed,verified:'settings-readback-only'});
      return record;
    }catch(e){await this.restore().catch(()=>{});throw e;}
  }
  async verify(){
    if(!this.record||this.record.state!=='attached')throw new Error('No active device proxy lease');
    if(await this.current()!==this.record.installed)throw new Error('Device proxy changed during the run');
    const lines=(await this.transport.adb(['reverse','--list'])).toString().split('\n');
    if(!lines.some(l=>{const p=l.trim().split(/\s+/);return p.at(-2)===this.record!.remote&&p.at(-1)===this.record!.target;}))throw new Error('Device reverse tunnel disappeared or changed');
  }
  async restore(){
    const r=this.record;if(!r||r.state==='restored')return;
    const current=await this.current();
    if(current===r.installed){
      await this.transport.shell(r.previous==='null'?['settings','delete','global','http_proxy']:['settings','put','global','http_proxy',r.previous]);
      if(await this.current()!==r.previous)throw new Error('Original proxy could not be restored');
    }else if(current!==r.previous){
      r.state='conflict';await this.store.put('proxy-leases',r.id,r);
      await this.store.event(r.runId,'proxy_restore_conflict',{leaseId:r.id,reason:'Proxy changed by another owner; current setting preserved'});
      throw new Error('Proxy ownership changed; manual reconciliation required');
    }
    const lines=(await this.transport.adb(['reverse','--list'])).toString().split('\n');
    const owned=(line:string)=>{const parts=line.trim().split(/\s+/);return parts.at(-2)===r.remote&&parts.at(-1)===r.target;};
    if(lines.some(owned)){
      await this.transport.adb(['reverse','--remove',r.remote]);
      if((await this.transport.adb(['reverse','--list'])).toString().split('\n').some(owned))throw new Error('Owned reverse tunnel remains after removal; cleanup requires retry');
    }
    r.state='restored';
    try{await this.store.put('proxy-leases',r.id,r);await this.store.event(r.runId,'proxy_restored',{leaseId:r.id});}
    catch(error){throw new ProxyEvidenceError(`Proxy was restored but cleanup evidence could not be persisted: ${String(error)}`,{cause:error});}
  }
}
