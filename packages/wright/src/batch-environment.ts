import {EnvironmentSettingsSchema,EnvironmentTransaction,type EnvironmentSettings,type DeviceSession} from '@vilox/device/integration';
import {digest} from './identity.js';
import type {ArtifactStore} from './runtime-ports.js';

/** The batch owns originals and restoration; attempts borrow only verified settings. */
export class BatchEnvironmentScope {
  failed=false;
  private registered=false;
  private current?:{signature:string;transaction:EnvironmentTransaction;groupId:string};
  private sequence=0;
  constructor(private readonly store:ArtifactStore,readonly batchId:string,private readonly session:DeviceSession){}
  get sessionId(){return this.session.id;}

  async prepare(raw:EnvironmentSettings|undefined,signal:AbortSignal){
    if(this.failed)throw new Error('Batch environment is unsettled; no later input may borrow it');
    try{
      signal.throwIfAborted();
      const settings=raw&&EnvironmentSettingsSchema.parse(raw),signature=settings&&digest(settings);
      if(this.current&&this.current.signature!==signature)await this.restore();
      signal.throwIfAborted();
      if(!settings)return;
      if(this.current){
        const prepared=await this.current.transaction.verify(signal);
        return{...prepared,scope:'batch' as const,batchId:this.batchId,groupId:this.current.groupId,reused:true};
      }
      if(!this.registered){
        await this.session.addCleanup('batch-environment:'+this.batchId,()=>this.restore(),this.batchId);
        this.registered=true;
      }
      const transaction=new EnvironmentTransaction(this.session.device,this.session.driver),groupId=this.batchId+':'+this.session.device.id+':'+ ++this.sequence;
      this.current={signature:signature!,transaction,groupId};
      const prepared=await transaction.apply(settings,signal);
      await this.store.event(this.batchId,'batch_environment_prepared',{...prepared,groupId,sessionId:this.session.id});
      return{...prepared,scope:'batch' as const,batchId:this.batchId,groupId,reused:false};
    }catch(error){this.failed=true;throw error;}
  }

  private async restore(){
    if(!this.current)return;
    const restored=await this.current.transaction.close();
    await this.store.event(this.batchId,'batch_environment_restored',{...restored,groupId:this.current.groupId,sessionId:this.session.id});
    this.current=undefined;
  }
}
