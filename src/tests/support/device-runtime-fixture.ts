import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {DeviceRuntime} from '../../../packages/device/dist/runtime.js';
import type {Driver} from '../../../packages/device/dist/driver.js';
import type {Action,Device,Observation,Element} from '@vela/device/protocol';
import {ActionRejectedError} from '../../../packages/device/dist/errors.js';
import {id} from '../../../packages/device/dist/identity.js';

export class LocalDriver implements Driver {
  actions:Action[]=[];reads=0;launches=0;closed=false;appId='tv.danmaku.bili';complete=true;enabled=true;
  failBeforeAction=false;failAfterAction=false;pending?:Promise<void>;pendingRead?:Promise<void>;
  constructor(readonly device:Device){}
  async launch(appId:string){this.appId=appId;this.launches++;return{mode:'reused' as const};}
  async observe():Promise<Observation>{
    if(this.pendingRead)await this.pendingRead;
    this.reads++;
    const parent:Element={id:'parent-'+this.reads,text:'测试卡片',description:'',resourceId:'card',className:'Card',clickable:false,visible:true,bounds:[0,0,200,300]};
    const button:Element={id:'button-'+this.reads,parentId:parent.id,nativeId:'native-'+this.reads,text:'下载',description:'',resourceId:'download',className:'Button',clickable:true,visible:true,enabled:this.enabled,bounds:[10,40,90,80]};
    return{id:'native-'+this.reads,deviceId:this.device.id,at:new Date().toISOString(),appId:this.appId,width:200,height:300,tree:'<hierarchy/>',treeFormat:'xml',treeComplete:this.complete,treeScope:'active-window',elements:[parent,button]};
  }
  async act(action:Action){if(this.failBeforeAction)throw new ActionRejectedError('target changed before dispatch');this.actions.push(action);if(this.pending)await this.pending;if(this.failAfterAction)throw Error('lost acknowledgement');}
  async reconnect(){}
  async close(){this.closed=true;}
  async startCapture(){return async()=>[];}
}
export async function runtimeFixture(timeout=1000){
  const root=await mkdtemp(path.join(os.tmpdir(),'mtest-runtime-'));
  const device:Device={id:id('local-fixture'),platform:'android',kind:'physical',name:'Local fake driver; no phone',status:'device'};
  const driver=new LocalDriver(device);
  const runtime=new DeviceRuntime(root,{discover:async()=>[device],makeDriver:()=>driver,nativeTimeoutMs:timeout});await runtime.initialize();
  const session=await runtime.open({deviceId:device.id,appId:driver.appId,owner:'local-test'});
  return{root,device,driver,runtime,session};
}
