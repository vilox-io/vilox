import {z} from 'zod';
import type {Observation} from './contracts.js';
import {ElementSchema} from './contracts.js';
import {ObservationUnavailableError,ActionRejectedError} from './errors.js';
import {decodePng} from './pixels.js';

export const ObservationRequestSchema=z.object({
  tree:z.object({scope:z.enum(['active-window','app','all-windows','subtree']),completeness:z.enum(['available','complete']),rootId:z.string().min(1).optional(),fallback:z.enum(['none','uiautomator']).optional()}).strict().refine(value=>(value.scope==='subtree')===Boolean(value.rootId),'Only subtree requests require an exact native root').optional(),
  image:z.enum(['none','context','screen','aligned']),
}).strict().refine(value=>value.image!=='aligned'||Boolean(value.tree),'Aligned images require a native tree scope');
export type ObservationRequest=z.infer<typeof ObservationRequestSchema>;
export interface ObservationOptions {screenshot?:boolean;tree?:boolean;completeTree?:boolean;request?:ObservationRequest}
export interface ObservationCoverage {
  request:ObservationRequest;
  tree:{state:'satisfied'|'partial'|'unavailable'|'not_requested';nativeScope:string;complete:boolean;rootId?:string;reason?:string};
  image:{state:'satisfied'|'unavailable'|'not_requested';alignment:'native-tree'|'device-screen'|'context-only'|'none';reason?:string};
  context:{deviceId:string;appId:string;windowIds:number[];startedAt:string;endedAt:string};
  satisfied:boolean;
}

export const ObservationCoverageSchema:z.ZodType<ObservationCoverage>=z.object({
 request:ObservationRequestSchema,
 tree:z.object({state:z.enum(['satisfied','partial','unavailable','not_requested']),nativeScope:z.string(),complete:z.boolean(),rootId:z.string().optional(),reason:z.string().optional()}).strict(),
 image:z.object({state:z.enum(['satisfied','unavailable','not_requested']),alignment:z.enum(['native-tree','device-screen','context-only','none']),reason:z.string().optional()}).strict(),
 context:z.object({deviceId:z.string(),appId:z.string(),windowIds:z.array(z.number().finite()),startedAt:z.string().datetime(),endedAt:z.string().datetime()}).strict(),satisfied:z.boolean(),
}).strict().superRefine((value,ctx)=>{
 const reject=(message:string)=>ctx.addIssue({code:'custom',message}),{request,tree,image}=value;
 if((!request.tree)!==(tree.state==='not_requested')||tree.rootId!==request.tree?.rootId)reject('Coverage differs from its declared native scope');
 if(request.tree&&(tree.state==='satisfied'&&request.tree.completeness==='complete'&&!tree.complete||tree.state==='partial'&&(request.tree.completeness!=='complete'||tree.complete)))reject('Coverage does not prove its requested completeness');
 const alignment=request.image==='none'?'none':request.image==='aligned'?'native-tree':request.image==='screen'?'device-screen':'context-only';
 if(image.alignment!==alignment||((request.image==='none')!==(image.state==='not_requested')))reject('Coverage differs from its declared image source');
 if(value.satisfied!==(tree.state!=='partial'&&tree.state!=='unavailable'&&image.state!=='unavailable'))reject('Coverage satisfaction differs from its collected evidence');
 if(Date.parse(value.context.endedAt)<Date.parse(value.context.startedAt))reject('Coverage capture ends before it starts');
});
export const ObservationSchema:z.ZodType<Observation>=z.object({
 id:z.string().min(1),deviceId:z.string().min(1),appId:z.string().min(1),at:z.string().datetime(),width:z.number().finite().positive(),height:z.number().finite().positive(),
 tree:z.string(),elements:z.array(ElementSchema),coverage:ObservationCoverageSchema.optional(),visibilityModel:z.enum(['per-node','ancestor-clipped']).optional(),treeComplete:z.boolean().optional(),treeScope:z.string().optional(),captureStartedAt:z.string().datetime().optional(),captureEndedAt:z.string().datetime().optional(),screenshot:z.string().optional(),screenshotWidth:z.number().int().positive().optional(),screenshotHeight:z.number().int().positive().optional(),rotation:z.number().finite().optional(),rotationSource:z.enum(['ios-xctest-orientation','harmony-window-orientation']).optional(),treeFormat:z.enum(['xml','json']).optional(),treeSource:z.string().optional(),deviceSnapshotId:z.string().optional(),deviceCapturedAtMs:z.number().finite().optional(),timings:z.record(z.string(),z.number().finite().nonnegative()).optional(),warnings:z.array(z.string()).optional(),treeError:z.string().optional(),treeErrorCode:z.string().optional(),
}).strict().superRefine((value,ctx)=>{
 const c=value.coverage;
 if(value.rotationSource!==undefined&&(!Number.isInteger(value.rotation)||value.rotation!<0||value.rotation!>3))ctx.addIssue({code:'custom',message:'Native rotation provenance requires a measured quarter-turn in 0..3'});
 if(value.captureStartedAt&&value.captureEndedAt&&Date.parse(value.captureEndedAt)<Date.parse(value.captureStartedAt)||c&&(c.context.deviceId!==value.deviceId||c.context.appId!==value.appId||c.context.startedAt!==value.captureStartedAt||c.context.endedAt!==value.captureEndedAt||c.tree.complete!==Boolean(value.treeComplete)))ctx.addIssue({code:'custom',message:'Observation coverage differs from its native capture'});
 if(c){
  const available=Boolean(value.tree&&!value.treeError&&!value.treeErrorCode),complete=available&&['all-unfiltered-windows','target-app-xctest-snapshot'].includes(c.tree.nativeScope)&&!(c.request.tree?.scope==='all-windows'&&c.tree.nativeScope==='target-app-xctest-snapshot');
  if(c.request.image==='none'&&value.screenshot)ctx.addIssue({code:'custom',message:'Observation contains pixels outside its declared image request'});
  if(c.tree.nativeScope!==(value.treeScope??'unknown')||c.tree.complete&&!complete||c.request.tree&&(available?['unavailable','not_requested'].includes(c.tree.state):c.tree.state!=='unavailable')||c.image.state==='satisfied'&&!value.screenshot||c.image.alignment==='native-tree'&&c.image.state==='satisfied'&&!available)ctx.addIssue({code:'custom',message:'Observation lacks its declared native or image evidence'});
 }
});

export function observationOptions(input:ObservationOptions={}):ObservationOptions&{request:ObservationRequest}{
  const request=ObservationRequestSchema.parse(input.request??{tree:input.tree===false?undefined:{scope:input.completeTree?'app':'active-window',completeness:input.completeTree?'complete':'available'},image:input.screenshot===false?'none':input.tree===false?'context':'aligned'});
  return{...input,request,tree:Boolean(request.tree),screenshot:request.image!=='none',completeTree:request.tree?.completeness==='complete'||request.tree?.scope==='all-windows'||request.tree?.scope==='subtree'};
}

/** Every platform returns the same evidence satisfaction contract. A partial
 * native tree remains usable for positive evidence, never for absence/count. */
export async function collectObservation(input:ObservationOptions,read:(options:ObservationOptions)=>Promise<Observation>):Promise<Observation>{
  const options=observationOptions(input),startedAt=new Date().toISOString(),began=performance.now();
  try{
    let observation=await read(options);const request=options.request;
    const nativeScope=observation.treeScope??'unknown';let available=Boolean(observation.tree&&!observation.treeError&&!observation.treeErrorCode);
    const completeNativeScopes=['all-unfiltered-windows','target-app-xctest-snapshot'];
    let complete=available&&observation.treeComplete===true&&completeNativeScopes.includes(nativeScope);
    // An App snapshot proves its App, but cannot prove all system windows.
    if(request.tree?.scope==='all-windows'&&nativeScope==='target-app-xctest-snapshot')complete=false;
    const root=request.tree?.rootId;
    if(root){
      const roots=observation.elements.filter(node=>node.nativeId===root);
      if(roots.length!==1){complete=false;available=false;observation={...observation,tree:'',elements:[],treeError:'Requested native subtree root is missing or ambiguous'};}
      else{
        const ids=new Set([roots[0]!.id]);let changed=true;
        while(changed){changed=false;for(const node of observation.elements)if(node.parentId&&ids.has(node.parentId)&&!ids.has(node.id)){ids.add(node.id);changed=true;}}
        const elements=observation.elements.filter(node=>ids.has(node.id)).map(node=>({...node,...(node.id===roots[0]!.id?{parentId:undefined}:{})}));
        observation={...observation,elements,tree:JSON.stringify({elements}),treeFormat:'json'};
      }
    }
    if(request.image!=='none'&&!observation.screenshot)throw new ObservationUnavailableError(request.image==='aligned'?'Requested image has no current aligned native evidence':'Requested context image has no current foreground pixels');
    if(request.image==='aligned'&&!available)throw new ObservationUnavailableError('Requested aligned image has no current native tree');
    if(request.image==='screen'){
      const pixels=decodePng(Buffer.from(observation.screenshot!,'base64'));
      if(!Number.isFinite(observation.width)||!Number.isFinite(observation.height)||observation.width<=0||observation.height<=0||Math.abs(pixels.width*observation.height-pixels.height*observation.width)>Math.max(observation.width,observation.height)||observation.screenshotWidth!==undefined&&observation.screenshotWidth!==pixels.width||observation.screenshotHeight!==undefined&&observation.screenshotHeight!==pixels.height)throw new ObservationUnavailableError('Independent screen pixels do not match their declared geometry');
    }
    const endedAt=new Date().toISOString();
    const coverage:ObservationCoverage={request,
      tree:{state:!request.tree?'not_requested':!available?'unavailable':request.tree.completeness==='complete'&&!complete?'partial':'satisfied',nativeScope,complete,...(root?{rootId:root}:{}),...(!available?{reason:observation.treeError??observation.treeErrorCode??'native tree unavailable'}:request.tree?.completeness==='complete'&&!complete?{reason:'requested native scope is not proven complete'}:{})},
      image:{state:request.image==='none'?'not_requested':'satisfied',alignment:request.image==='none'?'none':request.image==='aligned'?'native-tree':request.image==='screen'?'device-screen':'context-only'},
      context:{deviceId:observation.deviceId,appId:observation.appId,windowIds:[...new Set(observation.elements.flatMap(node=>node.windowId===undefined?[]:[node.windowId]))],startedAt:observation.captureStartedAt??startedAt,endedAt:observation.captureEndedAt??endedAt},satisfied:false};
    coverage.satisfied=coverage.tree.state!=='partial'&&coverage.tree.state!=='unavailable'&&coverage.image.state!=='unavailable';
    if(!observation.appId)throw new ObservationUnavailableError('Observation has no proven foreground context');
    return{...observation,treeComplete:complete,captureStartedAt:coverage.context.startedAt,captureEndedAt:coverage.context.endedAt,coverage,timings:{...observation.timings,contractTotalMs:performance.now()-began}};
  }catch(error){if(error&&typeof error==='object')Object.assign(error,{observationAttempt:{request:options.request,startedAt,endedAt:new Date().toISOString(),durationMs:performance.now()-began}});throw error;}
}

export function requireAlignedImage(observation:Observation){
  if(!hasAlignedImage(observation))throw new ActionRejectedError('This image does not prove alignment with the native tree');
}
export function hasAlignedImage(observation:Observation):observation is Observation&{screenshot:string}{return Boolean(observation.screenshot&&observation.tree&&!observation.treeError&&!observation.treeErrorCode&&(!observation.coverage||observation.coverage.image.state==='satisfied'&&observation.coverage.image.alignment==='native-tree'));}
/** Screen evidence proves current foreground pixels, independently of native
 * semantics. A reference/context image is never silently promoted to it. */
export function hasActionableImage(observation:Observation):observation is Observation&{screenshot:string}{return hasAlignedImage(observation)||Boolean(observation.screenshot&&observation.appId&&observation.width>0&&observation.height>0&&observation.coverage?.image.state==='satisfied'&&observation.coverage.image.alignment==='device-screen'&&observation.coverage.context.appId===observation.appId&&observation.coverage.context.deviceId===observation.deviceId);}
export function requireActionableImage(observation:Observation){if(!hasActionableImage(observation))throw new ActionRejectedError('Current foreground screen evidence is unavailable; reference images cannot authorize input');}
/** Completeness is a scoped proof, never just a successful tree read. */
export function provesApplicationTree(observation:Observation){return observation.treeComplete===true&&!observation.treeError&&!observation.treeErrorCode&&(!observation.coverage||observation.coverage.tree.complete&&['app','all-windows'].includes(observation.coverage.request.tree?.scope??''));}
