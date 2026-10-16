import { AndroidDriver, processExited } from '@vilox/device/integration';
import { hostname } from 'node:os';
import {localMachineIdentity} from './local-machine.js';
import { z } from 'zod';
import { Store, id } from './store.js';
import type { Device } from '@vilox/wright';

export interface ProxyTransport {
  adb(args:string[]):Promise<Buffer>;
  shell(args:string[]):Promise<Buffer>;
}
interface LeaseRecord {
  id:string; deviceId:string; runId:string; previous:string; installed?:string;
  remote?:string; target:string; state:'allocating'|'prepared'|'attached'|'restored'|'conflict';
  ownerPid:number; ownerHost:string; ownerMachineId:string;
}
export class ProxyEvidenceError extends Error {
  constructor(message:string,options?:ErrorOptions){super(message,options);this.name='ProxyEvidenceError';}
}

function recoveryRecord(value:unknown,leaseId:string,deviceId:string,machineId:string){
 const port=z.string().regex(/^tcp:[1-9]\d{0,4}$/).refine(value=>Number(value.slice(4))<=65535);
 const record=z.object({id:z.literal(leaseId),deviceId:z.literal(deviceId),runId:z.string().regex(/^[a-zA-Z0-9_.-]+$/),previous:z.string(),installed:z.string().optional(),remote:port.optional(),target:port,state:z.enum(['allocating','prepared','attached','restored','conflict']),ownerPid:z.number().int().positive(),ownerHost:z.string(),ownerMachineId:z.literal(machineId)}).parse(value);
 if(record.state!=='allocating'&&(!record.remote||record.installed!==`127.0.0.1:${record.remote.slice(4)}`))throw new Error('Proxy lease route identity is invalid');
 return record;
}
export async function proxyRecoveryStatus(store:Store,deviceId?:string){
 const pending=(await store.list<LeaseRecord>('proxy-leases')).filter(r=>(!deviceId||r.deviceId===deviceId)&&r.state!=='restored');if(!pending.length)return[];
 const machineId=await localMachineIdentity();return pending.map(r=>{
  let canRecover=false,reason='缺少可靠的本机所有权记录，需要人工核对';
  try{
   const record=recoveryRecord(r,r.id,r.deviceId,machineId);
   reason='所属进程仍在运行，不能接管';
   try{process.kill(record.ownerPid,0);}catch(error:any){
    if(error.code==='ESRCH'){canRecover=record.state!=='allocating';reason=canRecover?'所属进程已退出，可核对并恢复原代理':'反向端口分配结果未落盘，禁止猜测或删除映射';}
    else reason='无法确认所属进程已退出';
   }
  }catch{}
  return{id:r.id,deviceId:r.deviceId,runId:r.runId,state:r.state,canRecover,reason};
 });
}

/** A reversible route, never evidence that the tested App used it. */
export class AndroidProxyLease {
  private record?:LeaseRecord;
  constructor(private store:Store,private device:Device,private transport:ProxyTransport=new AndroidDriver(device)){}
  /** Caller holds DeviceLock.recoverResources for the abandoned device owner. */
  static async restoreAbandoned(store:Store,device:Device,leaseId:string,ownerPid:number,transport?:ProxyTransport){
    if(device.platform!=='android')throw new Error('Proxy recovery requires Android');
    const record=recoveryRecord(await store.get('proxy-leases',leaseId),leaseId,device.id,await localMachineIdentity());
    if(record.ownerPid!==ownerPid||!processExited(record.ownerPid))throw new Error('Proxy lease owner differs or is not confirmed exited');
    if(record.state==='restored')return record;
    const lease=new AndroidProxyLease(store,device,transport);lease.record=record;
    await lease.restore();return await store.get<LeaseRecord>('proxy-leases',leaseId);
  }
  private async current(){return (await this.transport.shell(['settings','get','global','http_proxy'])).toString().trim();}
  async attach(runId:string,proxy:string){
    if(this.record)throw new Error('Proxy lease already acquired');
    if(this.device.platform!=='android')throw new Error('Automatic proxy routing currently requires Android');
    const match=/^127\.0\.0\.1:(\d+)$/.exec(proxy);
    if(!match||Number(match[1])<1||Number(match[1])>65535)throw new Error('Proxy must be an owned loopback listener');
    const previous=await this.current();
    const target=`tcp:${match[1]}`;
    // Persist allocation intent BEFORE ADB: an unknown returned port is never guessed.
    const record:LeaseRecord={id:id('proxy'),deviceId:this.device.id,runId,previous,target,state:'allocating',ownerPid:process.pid,ownerHost:hostname(),ownerMachineId:await localMachineIdentity()};
    await this.store.put('proxy-leases',record.id,record);this.record=record;
    const port=(await this.transport.adb(['reverse','tcp:0',target])).toString().trim();
    if(!/^[1-9]\d{0,4}$/.test(port)||Number(port)>65535)throw new Error('ADB allocation result is unknown; durable proxy intent retained');
    record.remote=`tcp:${port}`;record.installed=`127.0.0.1:${port}`;record.state='prepared';
    try{
      await this.store.put('proxy-leases',record.id,record);
      if(await this.current()!==previous)throw new Error('Device proxy changed during preparation');
      await this.transport.shell(['settings','put','global','http_proxy',record.installed!]);
      if(await this.current()!==record.installed)throw new Error('Device proxy readback differs from requested route');
      record.state='attached';await this.store.put('proxy-leases',record.id,record);
      await this.store.event(runId,'proxy_attached',{leaseId:record.id,deviceId:this.device.id,proxy:record.installed,verified:'settings-readback-only'});
      return record;
    }catch(error){try{await this.restore();}catch(cleanup){throw new AggregateError([error,cleanup],'Proxy attachment failed and cleanup is unconfirmed');}throw error;}
  }
  async verify(){
    if(!this.record||this.record.state!=='attached')throw new Error('No active device proxy lease');
    if(await this.current()!==this.record.installed)throw new Error('Device proxy changed during the run');
    const lines=(await this.transport.adb(['reverse','--list'])).toString().split('\n');
    if(!lines.some(l=>{const p=l.trim().split(/\s+/);return p.at(-2)===this.record!.remote&&p.at(-1)===this.record!.target;}))throw new Error('Device reverse tunnel disappeared or changed');
  }
  async restore(){
    const r=this.record;if(!r||r.state==='restored')return;
    if(r.state==='allocating'||!r.remote||!r.installed)throw new Error('Proxy allocation result is unknown; inspect the durable intent and reverse mappings');
    const saved=recoveryRecord(await this.store.get('proxy-leases',r.id),r.id,r.deviceId,await localMachineIdentity());
    if(saved.runId!==r.runId||saved.ownerPid!==r.ownerPid||saved.target!==r.target||saved.previous!==r.previous||saved.remote&&saved.remote!==r.remote)throw new Error('Proxy lease ownership record changed');
    let lines=(await this.transport.adb(['reverse','--list'])).toString().split('\n');
    const owned=(line:string)=>{const parts=line.trim().split(/\s+/);return parts.at(-2)===r.remote&&parts.at(-1)===r.target;};
    if(lines.some(line=>{const parts=line.trim().split(/\s+/);return parts.at(-2)===r.remote&&!owned(line);})){r.state='conflict';await this.store.put('proxy-leases',r.id,r);throw new Error('Reverse route belongs to another owner; proxy and tunnel preserved');}
    const current=await this.current();
    if(current===r.installed){
      await this.transport.shell(r.previous==='null'?['settings','delete','global','http_proxy']:['settings','put','global','http_proxy',r.previous]);
      if(await this.current()!==r.previous)throw new Error('Original proxy could not be restored');
    }else if(current!==r.previous){
      r.state='conflict';await this.store.put('proxy-leases',r.id,r);
      await this.store.event(r.runId,'proxy_restore_conflict',{leaseId:r.id,reason:'Proxy changed by another owner; current setting preserved'});
      throw new Error('Proxy ownership changed; manual reconciliation required');
    }
    lines=(await this.transport.adb(['reverse','--list'])).toString().split('\n');
    if(lines.some(line=>{const parts=line.trim().split(/\s+/);return parts.at(-2)===r.remote&&!owned(line);})){r.state='conflict';await this.store.put('proxy-leases',r.id,r);throw new Error('Reverse route changed during proxy restoration; replacement preserved');}
    if(lines.some(owned)){
      await this.transport.adb(['reverse','--remove',r.remote!]);
      if((await this.transport.adb(['reverse','--list'])).toString().split('\n').some(owned))throw new Error('Owned reverse tunnel remains after removal; cleanup requires retry');
    }
    try{await this.store.put('proxy-leases',r.id,{...r,state:'restored'});await this.store.event(r.runId,'proxy_restored',{leaseId:r.id});r.state='restored';}
    catch(error){throw new ProxyEvidenceError(`Proxy was restored but cleanup evidence could not be persisted: ${String(error)}`,{cause:error});}
  }
}
