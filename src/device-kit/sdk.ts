import type {z} from 'zod';
import {DeviceClient,connectDeviceRuntime} from './client.js';
import {id} from './identity.js';
import {validateDeviceCall} from './operations.js';
import {SelectorSchema,type Selector} from './locator.js';
import type {OpenDeviceSession,SnapshotOptions,WaitCondition,BatchRequest,SemanticAction,DeviceSessionInfo,OperationReceipt,RuntimeSnapshot} from './runtime-contract.js';

export class DeviceOperationError extends Error {
  constructor(readonly receipt:OperationReceipt){super(receipt.error??`Device operation ${receipt.status}`);this.name='DeviceOperationError';}
}

export class DeviceSessionClient {
  private closed?:DeviceSessionInfo;
  constructor(readonly client:DeviceClient,readonly info:DeviceSessionInfo,private ownsClient=false){}
  private async execute<T>(method:string,input:unknown,requestId=id('request')):Promise<{receipt:OperationReceipt;value:T}>{
    if(this.closed)throw Error('Device session has closed');
    const receipt=await this.client.call<OperationReceipt>(method,validateDeviceCall(method,{sessionId:this.info.id,requestId,input}));
    if(receipt.status!=='completed')throw new DeviceOperationError(receipt);
    return{receipt,value:receipt.result as T};
  }
  async snapshot(options:Partial<z.input<typeof SnapshotOptions>>={}){return(await this.execute<RuntimeSnapshot>('snapshot',options)).value;}
  async act(snapshotId:string,action:z.input<typeof SemanticAction>,options:{requestId?:string;observeAfter?:boolean}={}){
    return this.execute<{dispatched:true;observation?:RuntimeSnapshot}>('act',{snapshotId,action,observeAfter:options.observeAfter??true},options.requestId);
  }
  async wait(condition:z.input<typeof WaitCondition>){return(await this.execute<RuntimeSnapshot>('wait',condition)).value;}
  async batch(request:z.input<typeof BatchRequest>,requestId?:string){return this.execute<{steps:unknown[];observation:RuntimeSnapshot}>('batch',request,requestId);}
  locator(selector:Selector){return new DeviceLocator(this,SelectorSchema.parse(selector));}
  async recover(options:{timeoutMs?:number}={}){return(await this.execute<{observation:RuntimeSnapshot;replayedActions:0}>('recover',options)).value;}
  async image(snapshotId:string){return this.client.call<{mimeType:'image/png';data:string;sha256:string}>('image',{sessionId:this.info.id,snapshotId});}
  async cancel(){return this.client.call('cancel',{sessionId:this.info.id});}
  async history(){return this.client.call<OperationReceipt[]>('history',{sessionId:this.info.id});}
  async close(){try{return this.closed??=(await this.client.call<DeviceSessionInfo>('close',{sessionId:this.info.id}));}finally{if(this.ownsClient)this.client.close();}}
}

/** Selectors are evaluated by the owned runtime at execution time, not saved coordinates. */
export class DeviceLocator {
  constructor(private session:DeviceSessionClient,readonly selector:Selector){}
  tap(options:{timeoutMs?:number;requestId?:string}={}){return this.session.batch({steps:[{kind:'tap',selector:this.selector,timeoutMs:options.timeoutMs??5000}]},options.requestId);}
  fill(text:string,options:{timeoutMs?:number;requestId?:string}={}){return this.session.batch({steps:[{kind:'fill',selector:this.selector,text,timeoutMs:options.timeoutMs??5000}]},options.requestId);}
  wait(options:Omit<z.input<typeof WaitCondition>,'selector'>={}){return this.session.wait({...options,selector:this.selector});}
}

export async function openDeviceSession(root:string,input:z.input<typeof OpenDeviceSession>){
  const client=await connectDeviceRuntime(root);
  try{const info=await client.call<DeviceSessionInfo>('open',input);return new DeviceSessionClient(client,info,true);}
  catch(error){client.close();throw error;}
}
