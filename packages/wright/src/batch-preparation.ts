import type {DeviceSession} from '@vilox/device/integration';
import {digest} from './identity.js';

export function semanticAppIdentity(app:Record<string,unknown>|undefined){
  const {contentReused:_reused,verificationGuard:_guard,...identity}=app??{};
  return identity;
}

/** A batch retains its exact Driver ownership, while every input supplies fresh
 * native readiness, installation and runtime guards before any business action. */
export class BatchPreparationScope {
  failed=false;
  private native?:string;
  private contexts=new Map<string,string>();
  constructor(readonly batchId:string,private readonly session:DeviceSession){}
  get sessionId(){return this.session.id;}
  async prepare(){
    if(this.failed)throw new Error('Batch preparation ownership is unsettled');
    const driver=this.session.trackedDriver;
    try{
      if(!driver.preparationIdentity){await driver.prepare?.();return{reused:false,guard:'unsupported'};}
      if(this.native){const current=digest(await driver.preparationIdentity());if(current!==this.native)throw new Error('Native preparation identity changed within the owned batch');return{reused:true,guard:current};}
      await driver.prepare?.();this.native=digest(await driver.preparationIdentity());return{reused:false,guard:this.native};
    }catch(error){this.failed=true;throw error;}
  }
  verify(key:string,app:Record<string,unknown>|undefined,runtime:Record<string,unknown>|undefined){
    const identity=semanticAppIdentity(app);
    const hash=digest({identity,runtime:runtime??null}),old=this.contexts.get(key);
    if(old&&old!==hash){this.failed=true;throw new Error('Installed App or native runtime changed within the bound batch; no action dispatched');}
    this.contexts.set(key,hash);return{identityHash:hash,reused:old===hash,appBytesReused:app?.contentReused===true};
  }
}
