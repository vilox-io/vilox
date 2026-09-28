import {targetRect,inside} from './viewport.js';
import {z} from 'zod';
import type {Element,Observation} from './contracts.js';
import {ActionRejectedError,TargetChangedError} from './errors.js';
const identity={resourceId:z.string().min(1).optional(),text:z.string().min(1).optional(),description:z.string().min(1).optional(),className:z.string().min(1).optional(),role:z.string().min(1).optional()};
const fields=z.object(identity).strict().refine(s=>Object.values(s).some(v=>v!==undefined),'Selector requires an identity');
export const SelectorSchema=z.object({...identity,within:z.union([fields,z.array(fields).min(1).max(8)]).optional()}).strict().refine(s=>Object.entries(s).some(([k,v])=>k!=='within'&&v!==undefined),'Selector requires an identity');
export type Selector=z.infer<typeof SelectorSchema>;
function matches(e:Element,s:Record<string,unknown>){return Object.entries(s).every(([k,v])=>v===undefined||e[k as keyof Element]===v);}
export class SelectorScopeMissingError extends ActionRejectedError {}
export function selectElements(elements:Element[],selector:Selector):Element[]{
 const {within,...target}=selector;
 let scoped:Element|undefined;
 for(const scope of within?(Array.isArray(within)?within:[within]):[]){
  const matchesInScope=elements.filter(e=>matches(e,scope)&&(!scoped||inside(e,scoped,elements)));
  if(!matchesInScope.length)throw new SelectorScopeMissingError('Container is missing');
  if(matchesInScope.length!==1)throw new ActionRejectedError('Container is ambiguous');
  scoped=matchesInScope[0];
 }
 return elements.filter(e=>matches(e,target)&&(!scoped||inside(e,scoped,elements)));

}
export function actionable(element:Element,obs:Pick<Observation,'elements'|'width'|'height'|'visibilityModel'>){return Boolean(targetRect(element,obs));}
export function resolveFresh(target:Element,previous:Observation,fresh:Observation){
 if(fresh.treeError||!fresh.appId||fresh.appId!==previous.appId||fresh.width!==previous.width||fresh.height!==previous.height)throw new ActionRejectedError('Screen context changed; observe again');
 const identity={resourceId:target.resourceId,text:target.text,description:target.description,className:target.className};
 const matches=fresh.elements.filter(e=>Object.entries(identity).every(([k,v])=>e[k as keyof Element]===v));
 const exact=matches.filter(e=>e.bounds.every((v,i)=>Math.abs(v-target.bounds[i]!)<5));
 if(exact.length!==1||!actionable(exact[0]!,fresh))throw new TargetChangedError('Target moved or is ambiguous, disabled or hidden');
 return exact[0]!;
}
export async function waitForTarget(read:()=>Promise<Observation>,selector:Selector,options:{timeoutMs:number;actionable?:boolean;cancelled?:()=>boolean;appId?:string}){
 const deadline=performance.now()+options.timeoutMs;let last:Element|undefined;
 while(true){
  if(options.cancelled?.())throw new ActionRejectedError('Execution cancelled');
  const observation=await read();
  if(options.appId&&observation.appId!==options.appId)throw new ActionRejectedError('Unexpected foreground App');
  // Reads do not dispatch actions. A cold launch can temporarily time out the
  // accessibility collector; remain inside the caller's existing wait budget.
  if(observation.treeError){
   last=undefined;
   if(performance.now()>=deadline)throw new ActionRejectedError('Tree unavailable within wait budget: '+observation.treeError);
   await new Promise(r=>setTimeout(r,Math.min(100,Math.max(0,deadline-performance.now()))));
   continue;
  }
  if(performance.now()>=deadline)throw new ActionRejectedError('Timed out waiting for a unique stable target');
  let matches:Element[];try{matches=selectElements(observation.elements,selector);}catch(e){if(e instanceof SelectorScopeMissingError)matches=[];else throw e;}
  if(matches.length>1)throw new ActionRejectedError('目标不唯一 (ambiguous); narrow the selector');
  const element=matches[0];
  if(element&&element.visible!==false&&(!options.actionable||(actionable(element,observation)&&last&&element.bounds.every((v,i)=>Math.abs(v-last!.bounds[i]!)<2))))return{element,observation};
  last=element;
  if(performance.now()>=deadline)throw new ActionRejectedError('Timed out waiting for a unique stable target');
  await new Promise(r=>setTimeout(r,Math.min(100,Math.max(0,deadline-performance.now()))));
 }
}
export function suggestSelector(element:Element,elements:Element[]):Selector|undefined{
 for(const key of ['resourceId','description','text'] as const){if(!element[key])continue;const candidate={[key]:element[key]};if(selectElements(elements,candidate).length===1)return candidate;}
 const candidate={resourceId:element.resourceId||undefined,text:element.text||undefined,description:element.description||undefined,className:element.className||undefined};
 if(Object.values(candidate).some(Boolean)&&selectElements(elements,candidate).length===1)return candidate;
 const byId=new Map(elements.map(e=>[e.id,e]));const chain:Record<string,string>[]=[];const seen=new Set<string>();let parent=element.parentId;
 while(parent&&chain.length<8&&!seen.has(parent)){seen.add(parent);const p=byId.get(parent);if(!p)break;
  const scope=Object.fromEntries(Object.entries({resourceId:p.resourceId,text:p.text,description:p.description,className:p.className}).filter(([,v])=>Boolean(v)));
  chain.unshift(scope);parent=p.parentId;
  for(let start=0;start<chain.length;start++){const scoped={...candidate,within:chain.slice(start)};try{if(selectElements(elements,scoped).length===1)return scoped;}catch{}}
 }
 return undefined;
}
