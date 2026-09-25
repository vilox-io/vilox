import { AndroidDriver } from './devices.js';
import { Store, id } from './store.js';
import type { Device } from './contracts.js';

export interface ProxyTransport {
  adb(args:string[]):Promise<Buffer>;
  shell(args:string[]):Promise<Buffer>;
}
interface LeaseRecord {
  id:string; deviceId:string; runId:string; previous:string; installed:string;
  remote:string; target:string; state:'prepared'|'attached'|'restored'|'conflict';
}

/** A reversible route, never evidence that the tested App used it. */
export class AndroidProxyLease {
  private record?:LeaseRecord;
  constructor(private store:Store,private device:Device,private transport:ProxyTransport=new AndroidDriver(device)){}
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
    const record:LeaseRecord={id:id('proxy'),deviceId:this.device.id,runId,previous,installed:`127.0.0.1:${port}`,remote:`tcp:${port}`,target,state:'prepared'};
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
    if(lines.some(l=>{const p=l.trim().split(/\s+/);return p.at(-2)===r.remote&&p.at(-1)===r.target;}))await this.transport.adb(['reverse','--remove',r.remote]);
    r.state='restored';await this.store.put('proxy-leases',r.id,r);
    await this.store.event(r.runId,'proxy_restored',{leaseId:r.id});
  }
}
