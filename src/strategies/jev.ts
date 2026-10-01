import {z} from 'zod';
import type {RuntimeSnapshot,RuntimeElement} from '@vela/device/protocol';
import {SemanticAction} from '@vela/device/protocol';

import type {AgentDecision,ExecutionStrategy} from '@vela/wright/strategy';
export type {AgentDecision,ExecutionStrategy} from '@vela/wright/strategy';
export interface JevOptions{apiKey?:string;model?:string;threshold?:number;request?:(input:any)=>Promise<any>}

/** Optional model policy. No ADB, device ownership, screenshots, or verdict logic lives here. */
export async function createJevStrategy(options:JevOptions):Promise<ExecutionStrategy>{
 if(!options.apiKey&&!options.request)throw Error('Jev requires an explicitly configured TypeSafe API key');
 const url=new URL('../../services/strategies/jev/policy.mjs',import.meta.url).href;
 const {TypeSafePolicy}=await import(url),policy=new TypeSafePolicy(options);
 return {async decide(goal,snapshot,history,texts){
  // Partial trees can supply positive action candidates; independent checks own absence/completion.
  if(snapshot.treeError||snapshot.omittedElements||!snapshot.elements.length)throw Error('Jev requires usable, unomitted action candidates');
  const all=new Map(snapshot.elements.map(e=>[e.id,e])),paths=new Map<string,string>();
  const nodePath=(e:RuntimeElement,seen=new Set<string>()):string=>{
   if(paths.has(e.id))return paths.get(e.id)!;
   if(seen.has(e.id))throw Error('Cyclic observation hierarchy');seen.add(e.id);
   const parent=e.parentId?all.get(e.parentId):undefined;
   const value=(parent?nodePath(parent,seen)+'.':'')+String(snapshot.elements.indexOf(e)+1);paths.set(e.id,value);return value;
  };
  const exposed=snapshot.elements.filter(e=>e.visible===true&&!e.password&&(!e.packageName||e.packageName===snapshot.appId)&&e.bounds[2]>e.bounds[0]&&e.bounds[3]>e.bounds[1]);
  const mapped=new Map(exposed.map(e=>[nodePath(e),e]));
  const focused=exposed.filter(e=>e.focused&&e.editable);
  const observation={phone:{packageName:snapshot.appId,isEditable:focused.length===1,inputElementId:focused.length===1?nodePath(focused[0]!):undefined},elements:exposed.map(e=>({
   ...e,id:nodePath(e),label:e.description,enabled:e.enabled===true,checkable:e.checked!==undefined,
   bounds:{left:e.bounds[0],top:e.bounds[1],right:e.bounds[2],bottom:e.bounds[3]},
  }))};
  const decision=await policy.decide({goal,observation,history,texts,apps:[]});
  const result:AgentDecision={status:decision.status,operation:decision.operation,latencyMs:decision.latencyMs,reason:decision.reason,requestedModel:decision.requestedModel,responseModel:decision.responseModel};
  if(decision.status!=='action')return result;
  const a=decision.action;
  if(a.type==='wait')return {...result,status:'wait'};
  let action:unknown;
  if(a.type==='tap-element'){
   const e=mapped.get(a.elementId);if(!e)throw Error('Jev target is outside this observation');action={type:'tap',ref:e.ref};
  }else if(a.type==='type'){
   if(focused.length!==1||!texts.includes(a.text))throw Error('Jev text is not an explicit case value or focus is ambiguous');
   action={type:'fill',ref:focused[0]!.ref,text:a.text};
  }else if(a.type==='global'&&a.name==='back')action={type:'back'};
  else if(a.type==='swipe'){
   if(!mapped.get(a.regionId)?.scrollable)throw Error('Jev scroll region is not available');
   action={type:'swipe',fromX:a.startX/snapshot.width,fromY:a.startY/snapshot.height,toX:a.endX/snapshot.width,toY:a.endY/snapshot.height,durationMs:a.duration};
  }else throw Error('Unsupported policy action');
  return {...result,action:SemanticAction.parse(action)};
 }};
}

export function createJevStrategyFromEnvironment(){return createJevStrategy({apiKey:process.env.TYPESAFE_API_KEY,model:process.env.TYPESAFE_MODEL??'jev-latest'});}
