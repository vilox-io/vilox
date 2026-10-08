import {z} from 'zod';
import {id} from './identity.js';
import {processExited} from './lease.js';
import {ActionRejectedError} from './errors.js';
import type {Driver} from './driver.js';
import type {DeviceOwnership} from './native-process.js';
import type {DeviceLeaseStore} from './allocator.js';
import type {Recording,RecordingResult} from './recording.js';
import type {DeviceFrameSource} from './frames.js';

export const LocalDriverRecord=z.object({
 id:z.string(),sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),
 kind:z.literal('local-driver'),backend:z.enum(['android','harmony']),state:z.enum(['idle','closing','closed']),
 active:z.array(z.object({id:z.string(),method:z.string()}).strict()),uncertain:z.boolean(),
 children:z.array(z.object({name:z.string(),reference:z.string()}).strict()),background:z.array(z.string()),
}).strict();
export type LocalDriverRecord=z.infer<typeof LocalDriverRecord>;

/** The default driver's ledger is a parent of its existing session resources. */
export class LocalDriverOwnership {
 private readonly record:LocalDriverRecord;
 private initialized?:Promise<void>;
 private persistence=Promise.resolve();
 private readonly work=new Set<Promise<unknown>>();
 private closing?:Promise<void>;
 readonly scope:DeviceOwnership;
 constructor(private readonly ownership:DeviceOwnership,backend:'android'|'harmony'){
  this.record={id:ownership.sessionId,sessionId:ownership.sessionId,deviceId:ownership.deviceId,ownerPid:process.pid,kind:'local-driver',backend,state:'idle',active:[],uncertain:false,children:[],background:[]};
  this.scope={...ownership,retainProcess:async(reference,cleanup)=>{await this.child('native-process',reference);await ownership.retainProcess?.(reference,cleanup);},retainResource:async(name,cleanup,reference)=>{await this.child(name,reference);await ownership.retainResource?.(name,cleanup,reference,'driver');}};
 }
 private save(){const saving=this.persistence.then(()=>this.ownership.store.put('native-drivers',this.record.id,this.record));this.persistence=saving.catch(()=>{});return saving;}
 initialize(){if(!this.initialized){const pending=this.save();this.initialized=pending;void pending.catch(()=>{if(this.initialized===pending)this.initialized=undefined;});}return this.initialized;}
 private async child(name:string,reference:string){await this.initialize();if(!this.record.children.some(child=>child.name===name&&child.reference===reference))this.record.children.push({name,reference});await this.save();}
 private async operation<T>(method:string,operation:()=>Promise<T>){
  await this.initialize();if(this.record.state!=='idle'&&!((method==='recording.stop'||method==='frame.close')&&this.record.state==='closing'))throw new ActionRejectedError('Native driver is closing or closed');
  const active={id:id('native_call'),method};this.record.active.push(active);await this.save();
  try{return await operation();}
  catch(error){this.record.uncertain=true;throw error;}
  finally{this.record.active=this.record.active.filter(call=>call.id!==active.id);await this.save();}
 }
 private run<T>(method:string,operation:()=>Promise<T>){const work=this.operation(method,operation);this.work.add(work);void work.then(()=>this.work.delete(work),()=>this.work.delete(work));return work;}
 private close(driver:Driver){
  if(this.closing)return this.closing;if(this.record.state==='closed')return this.save();
  const closing=(async()=>{
   await this.initialize();this.record.state='closing';await this.save();while(this.work.size)await Promise.allSettled([...this.work]);
   await driver.close?.();while(this.work.size)await Promise.allSettled([...this.work]);if(this.record.background.length)throw new Error('Native driver still owns an unfinished recording');
   this.record.active=[];this.record.uncertain=false;this.record.state='closed';await this.save();
  })();this.closing=closing;void closing.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return closing;
 }
 bind(driver:Driver):Driver{
  return new Proxy(driver,{get:(target,key)=>{
   if(key==='initializeOwnership')return()=>this.initialize();
   if(key==='close')return()=>this.close(target);
   if(key==='platformTransport'&&target.platformTransport){const port=target.platformTransport;return{platform:port.platform,adb:(args:string[],timeout?:number)=>this.run('adb',()=>port.adb(args,timeout)),shell:(args:string[],timeout?:number)=>this.run('shell',()=>port.shell(args,timeout))};}
   const value=Reflect.get(target,key);
   if(key==='openFrameSource'&&typeof value==='function')return()=>this.run('openFrameSource',async()=>{
    const source:DeviceFrameSource=await Reflect.apply(value,target,[]);
    return{
     deviceId:source.deviceId,source:source.source,mode:source.mode,latest:()=>source.latest(),
     next:request=>this.run('frame.next',()=>source.next(request)),
     ...(source.captureFresh?{captureFresh:(request?:Parameters<NonNullable<DeviceFrameSource['captureFresh']>>[0])=>this.run('frame.captureFresh',()=>source.captureFresh!(request))}:{}),
     ...(source.droppedFrames?{droppedFrames:()=>source.droppedFrames!()}:{}),
     close:()=>this.record.state==='closed'?Promise.resolve():this.run('frame.close',()=>source.close()),
    } satisfies DeviceFrameSource;
   });
   if(key==='createRecording'&&typeof value==='function')return(...args:unknown[])=>{
    const recording:Recording=Reflect.apply(value,target,args),reference=id('recording');let stopped:RecordingResult|undefined;
    return{start:()=>this.run('recording.start',async()=>{this.record.background.push(reference);await this.save();await recording.start();}),quiesce:()=>recording.quiesce(),stop:()=>stopped&&this.record.state==='closed'&&!this.record.background.includes(reference)?Promise.resolve(stopped):this.run('recording.stop',async()=>{const result=stopped??=await recording.stop(),previous=this.record.background;this.record.background=previous.filter(item=>item!==reference);try{await this.save();}catch(error){this.record.background=previous;throw error;}return result;})} satisfies Recording;
   };
   return typeof value==='function'?(...args:unknown[])=>this.run(String(key),async()=>Reflect.apply(value,target,args)):value;
  }});
 }
 /** A departed owner and completed children cannot turn an unknown native call into proof. */
 static async recover(store:DeviceLeaseStore,sessionId:string,deviceId:string,ownerPid:number,backend:'android'|'harmony',cleanChild:(child:{name:string;reference:string})=>Promise<boolean>){
  if(!processExited(ownerPid))throw new Error('Local driver owner is still live');
  const record=LocalDriverRecord.parse(await store.get('native-drivers',sessionId));
  if(record.id!==sessionId||record.sessionId!==sessionId||record.deviceId!==deviceId||record.ownerPid!==ownerPid||record.backend!==backend)throw new Error('Local driver ownership differs');
  if(record.state==='closed')return true;
  if(record.active.length||record.uncertain||record.background.length)return false;
  for(const child of record.children)if(!await cleanChild(child))return false;
  await store.put('native-drivers',sessionId,{...record,state:'closed'});return true;
 }
}
