import {z} from 'zod';
import {ActionRejectedError,hasActionableImage,decodePng,ScreenTextCaptureSchema,ScreenTextConfigSchema,type ScreenTextCapture,type ScreenTextResult} from '@vilox/device/integration';
import {ImageRegionSchema,type Observation,type Device} from '@vilox/device/protocol';
import {GroundedTargetSchema} from './grounding.js';
import {canonical,bytesHash} from './identity.js';

const identity=z.string().min(1).max(256),hash=z.string().regex(/^[a-f0-9]{64}$/),finite=z.number().finite();
const box=z.object({x:finite,y:finite,width:finite.positive(),height:finite.positive()}).strict();
export const ScreenTextQuerySchema=z.object({text:z.string().min(1).max(4000),match:z.enum(['exact','contains']),minConfidence:finite.min(0).max(1),region:ImageRegionSchema.optional()}).strict();
export type ScreenTextQuery=z.infer<typeof ScreenTextQuerySchema>;
export const ScreenTextReadRequestSchema=z.object({config:ScreenTextConfigSchema}).strict();
export const ScreenTextLocateRequestSchema=z.object({config:ScreenTextConfigSchema,query:ScreenTextQuerySchema}).strict();
export const ScreenTextFallbackSchema=ScreenTextLocateRequestSchema.extend({nativeTimeoutMs:z.number().int().min(0).max(30000)}).strict();
export type ScreenTextReadRequest=z.infer<typeof ScreenTextReadRequestSchema>;
export type ScreenTextLocateRequest=z.infer<typeof ScreenTextLocateRequestSchema>;
export const ScreenTextResultSchema=z.object({protocolVersion:z.literal(1),resultId:identity,scope:z.literal('screen_text'),source:z.literal('apple-vision'),status:z.enum(['completed','unavailable','failed']),imageHash:hash,configHash:hash,config:ScreenTextConfigSchema,capture:ScreenTextCaptureSchema,pixelWidth:z.number().int().positive().max(16384),pixelHeight:z.number().int().positive().max(16384),helperSha256:hash.optional(),assetsDigest:hash.optional(),host:z.object({platform:z.string().min(1).max(64),arch:z.string().min(1).max(64),release:z.string().min(1).max(128)}).strict(),engine:z.object({revision:z.number().int().positive(),hostVersion:z.string().min(1).max(128),computeDevice:z.literal('cpu').optional()}).strict().optional(),lines:z.array(z.object({id:identity,text:z.string().min(1).max(8192),confidence:finite.min(0).max(1),geometry:z.enum(['full','clipped-to-image']),readonlyOnly:z.boolean(),rawBounds:box,bounds:box}).strict()).max(2048),truncated:z.literal(false),timings:z.object({totalMs:finite.nonnegative(),validationMs:finite.nonnegative(),assetsMs:finite.nonnegative(),recognitionMs:finite.nonnegative(),cleanupMs:finite.nonnegative()}).strict(),issue:z.object({code:z.string().min(1).max(128),stage:z.enum(['input','asset','host','recognition','cleanup']),nextAction:z.string().min(1).max(4000)}).strict().optional(),limitations:z.array(z.string().max(4000)).max(32)}).strict().superRefine((value,ctx)=>{
 const reject=(message:string)=>ctx.addIssue({code:'custom',message});
 if(value.configHash!==screenTextConfigHash(value.config))reject('OCR configuration hash differs');
 if(value.status==='completed'&&(!value.helperSha256||!value.assetsDigest||!value.engine||value.engine.revision!==value.config.revision||value.issue))reject('Completed OCR lacks its exact helper/asset/engine identity');
 if(value.status!=='completed'&&(!value.issue||value.lines.length))reject('Uncompleted OCR must retain an issue and no candidates');
 if(new Set(value.lines.map(line=>line.id)).size!==value.lines.length||Buffer.byteLength(JSON.stringify(value.lines))>1024*1024)reject('OCR candidates exceed identity or byte limits');
 for(const line of value.lines){
  const a=line.rawBounds,b=line.bounds,w=value.pixelWidth,h=value.pixelHeight,x=Math.max(0,a.x),y=Math.max(0,a.y),right=Math.min(w,a.x+a.width),bottom=Math.min(h,a.y+a.height),clipped=a.x<0||a.y<0||a.x+a.width>w||a.y+a.height>h;
  if(a.x < -w||a.y < -h||a.width>2*w||a.height>2*h||right<=x||bottom<=y||Math.abs(b.x-x)>1e-6||Math.abs(b.y-y)>1e-6||Math.abs(b.width-(right-x))>1e-6||Math.abs(b.height-(bottom-y))>1e-6||line.geometry!==(clipped?'clipped-to-image':'full')||line.readonlyOnly!==clipped)reject('OCR candidate geometry is not its exact image intersection');
 }
});
export const GroundedScreenTextTargetSchema=GroundedTargetSchema.extend({screenText:z.object({resultId:identity,lineId:identity,configHash:hash,config:ScreenTextConfigSchema,capture:ScreenTextCaptureSchema,query:ScreenTextQuerySchema,pixelWidth:z.number().int().positive(),pixelHeight:z.number().int().positive(),bounds:box}).strict()}).strict().superRefine((target,ctx)=>{
 const ocr=target.screenText,b=ocr.bounds;
 if(ocr.configHash!==screenTextConfigHash(ocr.config)||target.observationId!==ocr.capture.observationId||target.appId!==ocr.capture.appId||b.x<0||b.y<0||b.x+b.width>ocr.pixelWidth||b.y+b.height>ocr.pixelHeight||Math.abs(target.bounds.x-b.x/ocr.pixelWidth)>1e-9||Math.abs(target.bounds.y-b.y/ocr.pixelHeight)>1e-9||Math.abs(target.bounds.width-b.width/ocr.pixelWidth)>1e-9||Math.abs(target.bounds.height-b.height/ocr.pixelHeight)>1e-9)ctx.addIssue({code:'custom',message:'Grounded OCR provenance differs from its capture, config or full PNG box'});
});
export type GroundedScreenTextTarget=z.infer<typeof GroundedScreenTextTargetSchema>;
export const ScreenTextInputSchema=z.discriminatedUnion('type',[z.object({type:z.literal('tap'),target:GroundedScreenTextTargetSchema}).strict(),z.object({type:z.literal('fill'),target:GroundedScreenTextTargetSchema,text:z.string().max(10000)}).strict()]);
export type ScreenTextInput=z.infer<typeof ScreenTextInputSchema>;
export function screenTextConfigHash(config:z.infer<typeof ScreenTextConfigSchema>){return bytesHash(Buffer.from('vilox.screen-text.config.v1\n'+canonical(config)));}
/** No default rotation or timestamp: OCR belongs to a proved original screen capture. */
export function screenTextCapture(observation:Observation,platform:Device['platform']):ScreenTextCapture{
 if(!hasActionableImage(observation))throw new ActionRejectedError('Screen text requires actionable foreground screen pixels');
 if(!observation.screenshot||Buffer.from(observation.screenshot,'base64').toString('base64')!==observation.screenshot)throw new ActionRejectedError('Screen text requires original canonical PNG bytes');
 const png=Buffer.from(observation.screenshot,'base64');if(!png.length||png.length>16*1024*1024)throw new ActionRejectedError('Screen text PNG exceeds the original image byte bound');
 try{const image=decodePng(png);if(observation.screenshotWidth!==undefined&&observation.screenshotWidth!==image.width||observation.screenshotHeight!==undefined&&observation.screenshotHeight!==image.height)throw new Error('PNG dimensions differ');}catch{throw new ActionRejectedError('Screen text requires a valid original bounded PNG with matching measured dimensions');}
 const source=platform==='ios'?'ios-xctest-orientation':platform==='harmony'?'harmony-window-orientation':undefined;
 if(source&&observation.rotationSource!==source||!Number.isInteger(observation.rotation)||observation.rotation!<0||observation.rotation!>3)throw new ActionRejectedError('Screen text rotation binding requires the selected platform native source and a measured quarter-turn in 0..3');
 try{return ScreenTextCaptureSchema.parse({deviceId:observation.deviceId,appId:observation.appId,observationId:observation.id,captureStartedAt:observation.captureStartedAt,captureEndedAt:observation.captureEndedAt,imageSource:'device-screen',logicalGeometry:{width:observation.width,height:observation.height},rotation:observation.rotation!*90});}
 catch{throw new ActionRejectedError('Screen text capture identity, timing or rotation is unproved; obtain a fresh native screen capture');}
}
export function validateScreenTextResult(raw:unknown,observation:Observation,config:z.infer<typeof ScreenTextConfigSchema>,platform:Device['platform']):ScreenTextResult{
 const result=ScreenTextResultSchema.parse(raw),capture=screenTextCapture(observation,platform),png=Buffer.from(observation.screenshot!,'base64'),geometry=decodePng(png);
 if(result.imageHash!==bytesHash(png)||canonical(result.capture)!==canonical(capture)||canonical(result.config)!==canonical(config)||result.pixelWidth!==geometry.width||result.pixelHeight!==geometry.height)throw new ActionRejectedError('OCR result differs from the exact requested capture, configuration or PNG');
 return result;
}
export function matchingScreenText(result:ScreenTextResult,input:ScreenTextQuery){
 result=ScreenTextResultSchema.parse(result);const query=ScreenTextQuerySchema.parse(input);
 return result.lines.filter(line=>{
  if(line.confidence<query.minConfidence||!(query.match==='exact'?line.text===query.text:line.text.includes(query.text)))return false;
  const r=query.region,b=line.bounds;
  return !r||b.x/result.pixelWidth>=r.x&&b.y/result.pixelHeight>=r.y&&(b.x+b.width)/result.pixelWidth<=r.x+r.width&&(b.y+b.height)/result.pixelHeight<=r.y+r.height;
 });
}
export function groundScreenText(result:ScreenTextResult,query:ScreenTextQuery,reference:string):{status:'found';target:GroundedScreenTextTarget}|{status:'not_found'|'unavailable'|'ambiguous'|'rejected';reason:string}{
 result=ScreenTextResultSchema.parse(result);query=ScreenTextQuerySchema.parse(query);
 if(result.status==='unavailable')return{status:'unavailable',reason:result.issue!.code};
 if(result.status!=='completed')return{status:'rejected',reason:result.issue?.code??'SCREEN_TEXT_FAILED'};
 const matches=matchingScreenText(result,query);
 if(!matches.length)return{status:'not_found',reason:'No literal text candidate satisfies the explicit confidence and frame region'};
 if(matches.length!==1)return{status:'ambiguous',reason:'Multiple OCR candidates match; narrow the explicit query or region'};
 const line=matches[0]!;
 if(result.truncated||line.readonlyOnly||line.geometry!=='full')return{status:'rejected',reason:'Clipped or truncated OCR is read-only and cannot authorize input'};
 const bounds={x:line.bounds.x/result.pixelWidth,y:line.bounds.y/result.pixelHeight,width:line.bounds.width/result.pixelWidth,height:line.bounds.height/result.pixelHeight};
 if(bounds.width*result.capture.logicalGeometry.width<1||bounds.height*result.capture.logicalGeometry.height<1)return{status:'rejected',reason:'OCR target is smaller than one native coordinate unit'};
 return{status:'found',target:GroundedScreenTextTargetSchema.parse({observationId:result.capture.observationId,appId:result.capture.appId,imageHash:result.imageHash,reference,bounds,reason:'Exactly one literal OCR candidate',screenText:{resultId:result.resultId,lineId:line.id,configHash:result.configHash,config:result.config,capture:result.capture,query,pixelWidth:result.pixelWidth,pixelHeight:result.pixelHeight,bounds:line.bounds}})};
}
export function screenTextContextMatches(target:GroundedScreenTextTarget,observation:Observation,platform:Device['platform']){
 const fresh=screenTextCapture(observation,platform),old=target.screenText.capture;
 return fresh.deviceId===old.deviceId&&fresh.appId===old.appId&&fresh.rotation===old.rotation&&canonical(fresh.logicalGeometry)===canonical(old.logicalGeometry)&&Date.parse(fresh.captureStartedAt)>=Date.parse(old.captureEndedAt);
}
export interface ScreenTextProjection {
 scope:'screen_text';source:'apple-vision';status:ScreenTextResult['status'];resultId:string;imageHash:string;configHash:string;config:ScreenTextResult['config'];capture:ScreenTextCapture;
 lines:Array<{id:string;text:string;confidence:number;bounds:ScreenTextResult['lines'][number]['bounds'];geometry:ScreenTextResult['lines'][number]['geometry'];readonlyOnly:boolean}>;omittedLines:number;truncatedFields:number;truncated:boolean;issue?:ScreenTextResult['issue'];
}
export function projectScreenText(raw:unknown):ScreenTextProjection{
 const result=ScreenTextResultSchema.parse(raw),lines:ScreenTextProjection['lines']=[];let used=0,truncatedFields=0;
 for(const line of result.lines.slice(0,50)){
  const text=line.text.slice(0,512);if(text!==line.text)truncatedFields++;
  const value={id:line.id,text,confidence:line.confidence,bounds:line.bounds,geometry:line.geometry,readonlyOnly:line.readonlyOnly},size=JSON.stringify(value).length;
  if(used+size>16000)break;used+=size;lines.push(value);
 }
 const omittedLines=result.lines.length-lines.length;
 return{scope:result.scope,source:result.source,status:result.status,resultId:result.resultId,imageHash:result.imageHash,configHash:result.configHash,config:result.config,capture:result.capture,lines,omittedLines,truncatedFields,truncated:omittedLines>0||truncatedFields>0,issue:result.issue};
}
