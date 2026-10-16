import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {z} from 'zod';
import type {Device} from './contracts.js';
import {requireAndroidTransport,type Driver} from './driver.js';
import {UnsupportedDeviceOperation} from './applications.js';
import {ActionRejectedError} from './errors.js';

const exec=promisify(execFile);
const categories=['extra-small','small','medium','large','extra-large','extra-extra-large','extra-extra-extra-large','accessibility-medium','accessibility-large','accessibility-extra-large','accessibility-extra-extra-large','accessibility-extra-extra-extra-large'] as const;
export const EnvironmentSettingsSchema=z.object({appearance:z.enum(['light','dark']).optional(),fontScale:z.number().min(.5).max(3.2).optional(),animationScale:z.number().min(0).max(10).optional(),contentSize:z.enum(categories).optional()}).strict().refine(value=>Object.values(value).some(v=>v!==undefined),'Choose at least one environment setting');
export type EnvironmentSettings=z.infer<typeof EnvironmentSettingsSchema>;
type Setting=keyof EnvironmentSettings;
export function environmentSupport(device:Device,setting:Setting){return device.platform==='android'?setting!=='contentSize':device.platform==='ios'&&device.kind==='simulator'?setting==='appearance'||setting==='contentSize':false;}

/** Exact stored values include Android's absent-row sentinel. Restoration never invents a default. */
export class EnvironmentTransaction {
 private readonly changed:{setting:Setting;before:string[];applied:string[]}[]=[];
 private used=false;
 constructor(private readonly device:Device,private readonly driver:Driver){}
 async read(setting:Setting):Promise<string[]>{
  if(!environmentSupport(this.device,setting))throw new UnsupportedDeviceOperation(`Environment ${setting} is unavailable on ${this.device.platform} ${this.device.kind}`);
  if(this.device.platform==='android'){
   const shell=(args:string[])=> (requireAndroidTransport(this.driver)).shell(args).then(value=>value.toString().trim());
   if(setting==='appearance'){const value=await shell(['cmd','uimode','night']),match=/^Night mode:\s*(yes|no|auto|custom)\s*$/i.exec(value);if(!match)throw new ActionRejectedError('Native appearance policy is unavailable');return[match[1]!.toLowerCase()];}
   const namespace=setting==='fontScale'?'system':'global',keys=setting==='fontScale'?['font_scale']:['window_animation_scale','transition_animation_scale','animator_duration_scale'],values:string[]=[];
   for(const key of keys){const value=await shell(['settings','get',namespace,key]);if(value!=='null'&&(!/^\d+(?:\.\d+)?$/.test(value)||!Number.isFinite(Number(value))))throw new ActionRejectedError('Native setting readback is missing or malformed');values.push(value);}return values;
  }
  const value=(await exec('xcrun',['simctl','ui',this.device.id,setting==='appearance'?'appearance':'content_size'],{timeout:10000})).stdout.trim().toLowerCase();
  if(!(setting==='appearance'?['light','dark']:categories).includes(value as any))throw new ActionRejectedError('Simulator environment readback is unknown');return[value];
 }
 private async write(setting:Setting,values:string[]){
  if(this.device.platform==='android'){
   const native=requireAndroidTransport(this.driver);
   if(setting==='appearance')await native.shell(['cmd','uimode','night',values[0]!]);
   else{const keys=setting==='fontScale'?['font_scale']:['window_animation_scale','transition_animation_scale','animator_duration_scale'];for(const [i,key] of keys.entries())await native.shell(['settings',values[i]==='null'?'delete':'put',setting==='fontScale'?'system':'global',key,...(values[i]==='null'?[]:[values[i]!])]);}
  }else await exec('xcrun',['simctl','ui',this.device.id,setting==='appearance'?'appearance':'content_size',values[0]!],{timeout:10000});
 }
 async apply(raw:EnvironmentSettings,signal?:AbortSignal){
  if(this.used)throw new ActionRejectedError('Environment transaction is single-use');this.used=true;
  const settings=EnvironmentSettingsSchema.parse(raw),entries=Object.entries(settings) as [Setting,string|number][];
  for(const [setting] of entries)if(!environmentSupport(this.device,setting))throw new UnsupportedDeviceOperation(`Environment ${setting} is unavailable on this target`);
  // Read every requested original before the first write. Register close with the device owner first.
  const originals=new Map<Setting,string[]>();for(const [setting] of entries){signal?.throwIfAborted();originals.set(setting,await this.read(setting));}
  for(const [setting,value] of entries){signal?.throwIfAborted();const before=originals.get(setting)!,applied=setting==='appearance'?[this.device.platform==='android'?value==='dark'?'yes':'no':String(value)]:Array(setting==='animationScale'?3:1).fill(String(value));
   // Keep partial mutations recoverable even when the native write fails midway.
   this.changed.push({setting,before,applied});await this.write(setting,applied);signal?.throwIfAborted();const actual=await this.read(setting);
   if(actual.length!==applied.length||actual.some((v,i)=>v!==applied[i]&&(!['fontScale','animationScale'].includes(setting)||Number(v)!==Number(applied[i]))))throw new Error(`Environment ${setting} write was not confirmed`);
  }
  return{deviceId:this.device.id,platform:this.device.platform,verified:true,settings:this.changed.map(entry=>({...entry}))};
 }
 async verify(signal?:AbortSignal){
  if(!this.used)throw new ActionRejectedError('Environment transaction has not been applied');
  for(const entry of this.changed){
   signal?.throwIfAborted();const actual=await this.read(entry.setting);signal?.throwIfAborted();
   if(actual.length!==entry.applied.length||actual.some((value,index)=>value!==entry.applied[index]&&(!['fontScale','animationScale'].includes(entry.setting)||Number(value)!==Number(entry.applied[index]))))throw new ActionRejectedError(`Environment ${entry.setting} changed outside this transaction`);
  }
  return{deviceId:this.device.id,platform:this.device.platform,verified:true,settings:this.changed.map(entry=>({...entry}))};
 }
 async close(){
  const restored:Setting[]=[],errors:unknown[]=[];
  for(const entry of [...this.changed].reverse())try{
   // Do not overwrite an independent user's edit during an active test.
   const current=await this.read(entry.setting);
   if(current.some((v,i)=>v!==entry.before[i]&&v!==entry.applied[i]&&(!['fontScale','animationScale'].includes(entry.setting)||Number(v)!==Number(entry.applied[i]))))throw new Error(`Environment ${entry.setting} changed outside this transaction`);
   await this.write(entry.setting,entry.before);const after=await this.read(entry.setting);if(JSON.stringify(after)!==JSON.stringify(entry.before))throw new Error(`Environment ${entry.setting} restoration differs`);restored.push(entry.setting);
  }catch(error){errors.push(error);}
  if(errors.length)throw new AggregateError(errors,'Environment restoration is incomplete');this.changed.length=0;return{deviceId:this.device.id,restored,verified:true};
 }
}
