import {z} from 'zod';
import {ActionRejectedError,decodePng,ObservationRequestSchema,ObservationSchema,ScreenTextConfigSchema,type Device,type Observation,type ScreenTextConfig,type ScreenTextResult} from '@vilox/device/integration';
import {AssertionDeadline,BudgetExceededError} from './budget.js';
import {canonical,bytesHash,id} from './identity.js';
import {ScreenTextResultSchema,screenTextConfigHash,validateScreenTextResult} from './screen-text.js';

/** A session is one declared observation transaction, never a cross-call cache. */
export const ObservationSessionRequestSchema=z.object({
 request:ObservationRequestSchema,screenText:z.array(ScreenTextConfigSchema).max(4).default([]),
}).strict().superRefine((value,ctx)=>{
 if(!value.request.tree&&value.request.image==='none')ctx.addIssue({code:'custom',message:'An observation session requires a native tree or image'});
 if(value.screenText.length&&!['screen','aligned'].includes(value.request.image))ctx.addIssue({code:'custom',message:'Screen text requires explicit screen or aligned pixels'});
});
export type ObservationSessionRequest=z.input<typeof ObservationSessionRequestSchema>;
const identity=z.string().min(1),ms=z.number().finite().nonnegative();
function observationImageHash(o:Observation){
 if(!o.screenshot)return;
 const png=Buffer.from(o.screenshot,'base64');
 if(png.length>16*1024*1024||png.toString('base64')!==o.screenshot)throw new ActionRejectedError('Session image requires a bounded original PNG');
 let pixels:ReturnType<typeof decodePng>;try{pixels=decodePng(png);}catch{throw new ActionRejectedError('Session image requires a valid bounded original PNG');}
 if(o.screenshotWidth!==undefined&&o.screenshotWidth!==pixels.width||o.screenshotHeight!==undefined&&o.screenshotHeight!==pixels.height||Math.abs(pixels.width*o.height-pixels.height*o.width)>Math.max(o.width,o.height))throw new ActionRejectedError('Session image geometry differs from its measured capture');
 return bytesHash(png);
}
export const ObservationSessionSummarySchema=z.object({
 schema:z.literal('vilox-observation-session-v1'),id:identity,observationId:identity,status:z.enum(['captured','partial']),
 acquisitions:z.literal(1),recognitions:z.number().int().min(0).max(4),reusedConfigs:z.number().int().min(0).max(3),
 timings:z.object({acquisitionMs:ms,screenTextMs:ms,totalMs:ms}).strict(),
}).strict().superRefine((value,ctx)=>{if(value.timings.acquisitionMs+value.timings.screenTextMs>value.timings.totalMs+.001)ctx.addIssue({code:'custom',message:'Session work exceeds its elapsed time'});});
export const ObservationSessionResultSchema=ObservationSessionSummarySchema.safeExtend({
 request:ObservationSessionRequestSchema,observation:ObservationSchema,platform:z.enum(['android','ios','harmony']),
 imageHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),
 screenText:z.array(z.object({result:ScreenTextResultSchema,evidenceId:identity}).strict()).max(4),
}).strict().superRefine((value,ctx)=>{
 const reject=(message:string)=>ctx.addIssue({code:'custom',message}),o=value.observation;
 if(value.observationId!==o.id||!o.coverage||canonical(value.request.request)!==canonical(o.coverage.request))reject('Session differs from its exact observation request');
 try{if(value.imageHash!==observationImageHash(o))reject('Session image differs from its original PNG');}catch(error){reject(error instanceof Error?error.message:'Invalid session image');}
 const configs=[...new Map(value.request.screenText.map(config=>[screenTextConfigHash(config),config])).values()];
 if(value.recognitions!==value.screenText.length||value.screenText.length>configs.length||configs.length&&!value.screenText.length||value.screenText.length<configs.length&&value.screenText.at(-1)?.result.status==='completed')reject('Session does not retain its attempted configuration prefix');
 for(const [index,entry] of value.screenText.entries()){
  const result=entry.result;
  if(!configs[index]||canonical(result.config)!==canonical(configs[index])||result.capture.observationId!==o.id||result.capture.deviceId!==o.deviceId||result.capture.appId!==o.appId||result.imageHash!==value.imageHash||result.capture.captureStartedAt!==o.captureStartedAt||result.capture.captureEndedAt!==o.captureEndedAt||result.capture.logicalGeometry.width!==o.width||result.capture.logicalGeometry.height!==o.height||result.capture.rotation!==o.rotation!*90)reject('Session recognition differs from its capture or configuration');
  if(index<value.screenText.length-1&&result.status!=='completed')reject('Session continued after a failed recognition');
  try{validateScreenTextResult(result,o,configs[index]!,value.platform);}catch{reject('Session text lacks its exact source, geometry or platform binding');}
 }
 const hashes=new Set(value.screenText.map(entry=>entry.result.configHash)),reused=value.request.screenText.filter(config=>hashes.has(screenTextConfigHash(config))).length-hashes.size;
 if(value.reusedConfigs!==reused||value.status!==(o.coverage?.satisfied&&value.screenText.length===configs.length&&value.screenText.every(entry=>entry.result.status==='completed')?'captured':'partial'))reject('Session completion differs from its evidence');
});
export type ObservationSessionResult=z.infer<typeof ObservationSessionResultSchema>;
export function observationSessionSummary(value:ObservationSessionResult){const {schema,id,observationId,status,acquisitions,recognitions,reusedConfigs,timings}=value;return ObservationSessionSummarySchema.parse({schema,id,observationId,status,acquisitions,recognitions,reusedConfigs,timings});}

export async function observeSession(input:ObservationSessionRequest,ports:{
 device:Pick<Device,'id'|'platform'>;appId:string;deadline:number;signal:AbortSignal;
 observe:(request:z.infer<typeof ObservationRequestSchema>,deadline:number)=>Promise<Observation>;
 recognize:(observation:Observation,config:ScreenTextConfig,deadline:number)=>Promise<{result:ScreenTextResult;evidenceId:string}>;
}):Promise<ObservationSessionResult>{
 const request=ObservationSessionRequestSchema.parse(input);
 if(!Number.isFinite(ports.deadline))throw new ActionRejectedError('Observation sessions require the original bounded deadline');
 const budget=new AssertionDeadline(0,ports.deadline),check=()=>{ports.signal.throwIfAborted();if(budget.expired)throw new BudgetExceededError('Observation session',budget.budgetMs);};
 check();const began=performance.now(),observation=ObservationSchema.parse(await ports.observe(structuredClone(request.request),budget.deadline)),acquisitionMs=performance.now()-began;check();
 if(observation.deviceId!==ports.device.id||observation.appId!==ports.appId)throw new ActionRejectedError('Observation session device or foreground App changed');
 if(!observation.coverage||canonical(observation.coverage.request)!==canonical(request.request))throw new ActionRejectedError('Observation session requires its exact declared collection request');
 const imageHash=observationImageHash(observation);check();
 const screenText:ObservationSessionResult['screenText']=[],configs=[...new Map(request.screenText.map(config=>[screenTextConfigHash(config),config])).values()],textBegan=performance.now();
 for(const config of configs){
  check();const read=await ports.recognize(structuredClone(observation),structuredClone(config),budget.deadline);check();
  const result=validateScreenTextResult(read.result,observation,config,ports.device.platform);
  screenText.push({result,evidenceId:read.evidenceId});
  if(result.status!=='completed')break;
 }
 const hashes=new Set(screenText.map(entry=>entry.result.configHash));
 check();const receipt=ObservationSessionResultSchema.parse({schema:'vilox-observation-session-v1',id:id('observation_session'),observationId:observation.id,platform:ports.device.platform,request,observation,imageHash,screenText,status:observation.coverage?.satisfied&&screenText.length===configs.length&&screenText.every(entry=>entry.result.status==='completed')?'captured':'partial',acquisitions:1,recognitions:screenText.length,reusedConfigs:request.screenText.filter(config=>hashes.has(screenTextConfigHash(config))).length-hashes.size,timings:{acquisitionMs,screenTextMs:performance.now()-textBegan,totalMs:performance.now()-began}});
 receipt.timings.totalMs=performance.now()-began;check();return receipt;
}
