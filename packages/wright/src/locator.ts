import {provesApplicationTree} from '@vilox/device/integration';
import {z} from 'zod';
import {AssertionDeadline,BudgetExceededError} from './budget.js';
import {ConditionWait,type ConditionWaitSummary} from './condition-wait.js';
import type {Element,Observation} from '@vilox/device/protocol';
import {ActionRejectedError,resolveFresh,targetGeometry,type TargetGeometry} from '@vilox/device/integration';

export const TextPatternSchema=z.object({pattern:z.string().max(1000),flags:z.string().regex(/^[imsuv]*$/)}).strict().superRefine((value,context)=>{try{new RegExp(value.pattern,value.flags);}catch{context.addIssue({code:'custom',message:'Invalid or stateful text pattern'});}});
export type TextPattern=z.infer<typeof TextPatternSchema>;
export type TextMatcher=string|TextPattern;
const textMatcher=z.union([z.string().min(1),TextPatternSchema]);
export function serializeText(value:string|RegExp):TextMatcher{return value instanceof RegExp?TextPatternSchema.parse({pattern:value.source,flags:value.flags}):textMatcher.parse(value);}
export function matchText(value:string,matcher:TextMatcher,contains=false){return typeof matcher==='string'?(contains?value.includes(matcher):value===matcher):new RegExp(matcher.pattern,matcher.flags).test(value);}

export interface LocatorIdentity {
  resourceId?:string;
  text?:TextMatcher;
  textContains?:string;
  description?:TextMatcher;
  descriptionContains?:string;
  placeholder?:TextMatcher;
  placeholderContains?:string;
  className?:string;
  role?:string;
  windowId?:number;
  windowType?:number;
  state?:'enabled'|'visible'|'selected'|'checked'|'focused'|'editable'|'clickable';
  within?:LocatorIdentity|LocatorIdentity[];
}
export type LocatorExpression=LocatorIdentity
  | {kind:'and';locators:LocatorExpression[]}
  | {kind:'or';locators:LocatorExpression[]}
  | {kind:'filter';locator:LocatorExpression;hasText?:TextMatcher;hasNotText?:TextMatcher;has?:LocatorExpression;hasNot?:LocatorExpression}
  | {kind:'descendant';ancestor:LocatorExpression;locator:LocatorExpression}
  | {kind:'nth';locator:LocatorExpression;index:number};

const identity={
  resourceId:z.string().min(1).optional(),text:textMatcher.optional(),textContains:z.string().min(1).optional(),
  description:textMatcher.optional(),descriptionContains:z.string().min(1).optional(),placeholder:textMatcher.optional(),placeholderContains:z.string().min(1).optional(),
  className:z.string().min(1).optional(),role:z.string().min(1).max(80).optional(),
  windowId:z.number().int().optional(),windowType:z.number().int().optional(),
  state:z.enum(['enabled','visible','selected','checked','focused','editable','clickable']).optional(),
};
export const LocatorIdentitySchema=z.object(identity).strict().refine(value=>Object.values(value).some(item=>item!==undefined),'Locator requires an identity');
const scopedIdentity=z.object({...identity,within:z.union([LocatorIdentitySchema,z.array(LocatorIdentitySchema).min(1).max(8)]).optional()}).strict()
  .refine(value=>Object.entries(value).some(([key,item])=>key!=='within'&&item!==undefined),'Locator requires an identity');
export const LocatorSchema:z.ZodType<LocatorExpression>=z.lazy(()=>z.union([
  scopedIdentity,
  z.object({kind:z.literal('and'),locators:z.array(LocatorSchema).min(2).max(16)}).strict(),
  z.object({kind:z.literal('or'),locators:z.array(LocatorSchema).min(2).max(16)}).strict(),
  z.object({kind:z.literal('filter'),locator:LocatorSchema,hasText:textMatcher.optional(),hasNotText:textMatcher.optional(),has:LocatorSchema.optional(),hasNot:LocatorSchema.optional()}).strict()
    .refine(value=>value.hasText!==undefined||value.hasNotText!==undefined||value.has!==undefined||value.hasNot!==undefined,'Filter requires a condition'),
  z.object({kind:z.literal('descendant'),ancestor:LocatorSchema,locator:LocatorSchema}).strict(),
  z.object({kind:z.literal('nth'),locator:LocatorSchema,index:z.number().int().min(-10000).max(10000)}).strict(),
]));

function isIdentity(locator:LocatorExpression):locator is LocatorIdentity{return !('kind'in locator);}
function matches(element:Element,locator:LocatorIdentity){
  if(locator.resourceId!==undefined&&element.resourceId!==locator.resourceId)return false;
  if((locator.text!==undefined||locator.textContains!==undefined)&&element.textAvailable===false)return false;
  if(locator.text!==undefined&&!matchText(element.text,locator.text))return false;
  if(locator.textContains!==undefined&&!element.text.includes(locator.textContains))return false;
  if(locator.description!==undefined&&!matchText(element.description,locator.description))return false;
  if(locator.descriptionContains!==undefined&&!element.description.includes(locator.descriptionContains))return false;
  if(locator.placeholder!==undefined&&(element.placeholder===undefined||!matchText(element.placeholder,locator.placeholder)))return false;
  if(locator.placeholderContains!==undefined&&!element.placeholder?.includes(locator.placeholderContains))return false;
  if(locator.className!==undefined&&element.className!==locator.className)return false;
  if(locator.role!==undefined&&element.role!==locator.role)return false;
  if(locator.windowId!==undefined&&element.windowId!==locator.windowId)return false;
  if(locator.windowType!==undefined&&element.windowType!==locator.windowType)return false;
  if(locator.state!==undefined&&element[locator.state]!==true)return false;
  return true;
}
function reading(element:Element){return [element.text,element.description,element.placeholder,element.stateDescription,element.hint].filter(Boolean).join(' ');}

interface LocatorContext{ancestors:Map<string,Set<string>>;descendants:Map<string,Element[]>}
function locatorContext(elements:Element[]):LocatorContext{
  const byId=new Map(elements.map(element=>[element.id,element])),ancestors=new Map<string,Set<string>>(),descendants=new Map<string,Element[]>();
  for(const element of elements){
    const parents=new Set<string>();let parent=element.parentId;
    while(parent&&!parents.has(parent)){parents.add(parent);const values=descendants.get(parent)??[];values.push(element);descendants.set(parent,values);parent=byId.get(parent)?.parentId;}
    ancestors.set(element.id,parents);
  }
  return{ancestors,descendants};
}

export class LocatorScopeMissingError extends ActionRejectedError {}
export interface WaitFailureCondition {id:string;description:string;selector:LocatorExpression}
export interface TargetWaitDiagnostic {
  polling?:ConditionWaitSummary;
  reason:NonNullable<TargetGeometry['reason']>|'not_found'|'scope_missing'|'ambiguous'|'unstable'|'tree_unavailable'|'foreground_changed'|'deadline'|'failure_condition';
  locator:LocatorExpression;observationId:string;candidateRefs:string[];blockerRefs?:string[];treeError?:string;treeComplete?:boolean;expectedAppId?:string;actualAppId?:string;failureCondition?:WaitFailureCondition;
}
export class TargetWaitError extends ActionRejectedError {
  readonly code='TARGET_NOT_READY';
  constructor(message:string,readonly diagnostic:TargetWaitDiagnostic){super(message);this.name='TargetWaitError';}
}

function locateWithContext(elements:Element[],locator:LocatorExpression,context:LocatorContext):Element[]{
  if(isIdentity(locator)){
    const {within,...target}=locator;let scope:Element|undefined;
    for(const parent of within?(Array.isArray(within)?within:[within]):[]){
      const found=elements.filter(element=>matches(element,parent)&&(!scope||context.ancestors.get(element.id)?.has(scope.id)));
      if(!found.length)throw new LocatorScopeMissingError('Locator container is missing');
      if(found.length!==1)throw new ActionRejectedError('Locator container is ambiguous');
      scope=found[0];
    }
    return elements.filter(element=>matches(element,target)&&(!scope||context.ancestors.get(element.id)?.has(scope.id)));
  }
  if(locator.kind==='and'){
    const sets=locator.locators.map(child=>new Set(optionalLocate(elements,child,context).map(element=>element.id)));
    return elements.filter(element=>sets.every(set=>set.has(element.id)));
  }
  if(locator.kind==='or'){
    const refs=new Set(locator.locators.flatMap(child=>optionalLocate(elements,child,context).map(element=>element.id)));
    return elements.filter(element=>refs.has(element.id));
  }
  if(locator.kind==='nth'){
    const selected=optionalLocate(elements,locator.locator,context),index=locator.index<0?selected.length+locator.index:locator.index;
    return index>=0&&index<selected.length?[selected[index]!]:[];
  }
  if(locator.kind==='descendant'){
    const ancestors=optionalLocate(elements,locator.ancestor,context),children=optionalLocate(elements,locator.locator,context);
    return children.filter(child=>ancestors.some(ancestor=>context.ancestors.get(child.id)?.has(ancestor.id)));
  }
  return locateWithContext(elements,locator.locator,context).filter(element=>{
    const children=context.descendants.get(element.id)??[],text=[reading(element),...children.map(reading)].join(' ');
    if((locator.hasText!==undefined||locator.hasNotText!==undefined)&&[element,...children].some(node=>node.textAvailable===false))throw new ActionRejectedError('Text filters require readable text throughout the candidate scope');
    if(locator.hasText!==undefined&&!matchText(text,locator.hasText,true))return false;
    if(locator.hasNotText!==undefined&&matchText(text,locator.hasNotText,true))return false;
    if(locator.has!==undefined&&!optionalLocate(children,locator.has,context).length)return false;
    if(locator.hasNot!==undefined&&optionalLocate(children,locator.hasNot,context).length)return false;
    return true;
  });
}
function optionalLocate(elements:Element[],locator:LocatorExpression,context:LocatorContext){try{return locateWithContext(elements,locator,context);}catch(error){if(error instanceof LocatorScopeMissingError)return[];throw error;}}
export function locate(elements:Element[],locator:LocatorExpression):Element[]{return locateWithContext(elements,locator,locatorContext(elements));}

/** Known foreign windows never become App evidence when the App tree is absent. */
export function applicationElements(observation:Observation){
 const byId=new Map(observation.elements.map(element=>[element.id,element]));
 return observation.elements.filter(element=>{let node:Element|undefined=element;const seen=new Set<string>();while(node&&!seen.has(node.id)){if(node.packageName)return node.packageName===observation.appId;seen.add(node.id);node=node.parentId?byId.get(node.parentId):undefined;}return true;});
}
export function locatorNeedsCompleteTree(locator:LocatorExpression):boolean{
 if(!('kind' in locator))return false;
 if(locator.kind==='filter')return locator.hasNot!==undefined||locator.hasNotText!==undefined||locatorNeedsCompleteTree(locator.locator)||Boolean(locator.has&&locatorNeedsCompleteTree(locator.has));
 if(locator.kind==='and'||locator.kind==='or')return locator.locators.some(locatorNeedsCompleteTree);
 if(locator.kind==='descendant')return locatorNeedsCompleteTree(locator.ancestor)||locatorNeedsCompleteTree(locator.locator);
 return locatorNeedsCompleteTree(locator.locator);
}
export function locateObservation(observation:Observation,locator:LocatorExpression){
 if(observation.treeError)throw new ActionRejectedError('UI tree is unavailable');
 if(!provesApplicationTree(observation)&&locatorNeedsCompleteTree(locator))throw new ActionRejectedError('Negative Locator filters require a complete UI scope');
 return locate(applicationElements(observation),locator);
}

/** Read a state without requiring actionability or inferring absence from a partial tree. */
export async function waitForLocatorState(read:()=>Promise<Observation>,locator:LocatorExpression,options:{state:'attached'|'visible'|'hidden'|'detached';timeoutMs:number;deadline?:number;appId:string;cancelled?:()=>boolean;failOn?:readonly WaitFailureCondition[];onWait?:(summary:ConditionWaitSummary)=>Promise<void>|void}){
 const budget=new AssertionDeadline(options.timeoutMs,options.deadline??Date.now()+options.timeoutMs),polling=new ConditionWait(budget,{source:'native',intervalMs:100,cancelled:options.cancelled});let diagnostic:TargetWaitDiagnostic|undefined;
 const expired=()=>budget.expired;
 const timeout=()=>diagnostic?new TargetWaitError(`Timed out waiting for Locator state ${options.state}: ${diagnostic.reason}`,{...diagnostic,polling:polling.summary()}):new BudgetExceededError('Locator state observation',options.timeoutMs);
 let sourceFailure:{error:unknown}|undefined;try{const sampled=await polling.run(async()=>{
  let observation:Observation;
  try{observation=await read();}catch(error){if(diagnostic&&expired()&&(error as {code?:string}).code==='TIMEOUT')throw timeout();throw error;}
  diagnostic={reason:'not_found',locator,observationId:observation.id,candidateRefs:[],treeComplete:observation.treeComplete};
  if(observation.appId!==options.appId)throw new TargetWaitError('Foreground App changed while waiting for Locator state',{...diagnostic,reason:'foreground_changed',expectedAppId:options.appId,actualAppId:observation.appId});
  if(!observation.treeError){
   let scopeUnavailable=false;
   for(const condition of options.failOn??[]){
    if(!provesApplicationTree(observation)&&locatorNeedsCompleteTree(condition.selector)){scopeUnavailable=true;continue;}
    let failures:Element[]=[];
    try{failures=locateObservation(observation,condition.selector);}catch(error){if(!(error instanceof LocatorScopeMissingError))throw error;}
    const visible=failures.filter(element=>element.visible===true&&targetGeometry({...element,enabled:true},observation).rect);
    if(visible.length&&!expired())throw new TargetWaitError(`Declared wait failure ${condition.id}: ${condition.description}`,{...diagnostic,reason:'failure_condition',candidateRefs:visible.slice(0,16).map(element=>element.id),failureCondition:structuredClone(condition)});
   }
   let candidates:Element[]=[];
   if(!provesApplicationTree(observation)&&locatorNeedsCompleteTree(locator))scopeUnavailable=true;
   else try{candidates=locateObservation(observation,locator);}catch(error){if(!(error instanceof LocatorScopeMissingError))throw error;}
   diagnostic.candidateRefs=candidates.slice(0,16).map(element=>element.id);
   if(candidates.length>1&&options.state!=='detached')throw new TargetWaitError('Locator is ambiguous; narrow it before waiting',{...diagnostic,reason:'ambiguous'});
   const element=candidates[0],geometry=element?targetGeometry({...element,enabled:true},observation):undefined;
   const visible=element?.visible===true&&Boolean(geometry?.rect),hidden=element?.visible===false||element?.visible===true&&!geometry?.rect;
   const ready=options.state==='attached'?Boolean(element):options.state==='visible'?visible:options.state==='detached'?candidates.length===0&&provesApplicationTree(observation):hidden||!element&&provesApplicationTree(observation);
   if(ready&&!scopeUnavailable&&!expired())return{state:'matched',value:observation} as const;
   diagnostic.reason=scopeUnavailable?'tree_unavailable':element?(geometry?.reason??'deadline'):'not_found';
  }else{diagnostic.reason='tree_unavailable';diagnostic.treeError=observation.treeError;if(observation.treeErrorCode==='HELPER_CONNECTION_CLOSED')throw new TargetWaitError('Tree connection closed while waiting for Locator state',diagnostic);}
  return{state:'pending',value:observation} as const;
 });if(sampled.reason==='matched')return sampled.value!;throw timeout();
 }catch(error){sourceFailure={error};if(error instanceof TargetWaitError)error.diagnostic.polling=polling.summary();throw error;}finally{try{await options.onWait?.(polling.summary());}catch(error){if(sourceFailure)throw new AggregateError([sourceFailure.error,error],'Target wait failed and its diagnostics could not be persisted',{cause:sourceFailure.error});throw error;}}
}

export function reusableLocatorObservation(observation:Observation|undefined,options:{appId?:string;completeTree?:boolean}):observation is Observation{
  const age=observation?Date.now()-Date.parse(observation.at):NaN;
  return Boolean(observation&&Number.isFinite(age)&&age>=0&&age<=1000&&observation.tree&&!observation.treeError&&!observation.treeErrorCode&&(!options.completeTree||provesApplicationTree(observation))&&(!options.appId||observation.appId===options.appId));
}
type LocatorWaitOptions={timeoutMs:number;deadline?:number;actionable?:boolean;interaction?:'touch';cancelled?:()=>boolean;appId?:string;initialObservation?:Observation;nativeRevalidation?:true;onWait?:(summary:ConditionWaitSummary)=>Promise<void>|void};

/** Resolve every target against the same two observations, under one wait budget. */
export async function waitForLocators(read:()=>Promise<Observation>,locators:LocatorExpression[],options:LocatorWaitOptions){
  if(!locators.length)throw new ActionRejectedError('At least one Locator is required');
  const completeTree=locators.some(locatorNeedsCompleteTree),budget=new AssertionDeadline(options.timeoutMs,options.deadline??Date.now()+options.timeoutMs),polling=new ConditionWait(budget,{source:'native',intervalMs:100,cancelled:options.cancelled});let last:(Element|undefined)[]=[],lastObservation:Observation|undefined;let initial=options.initialObservation,lastFailure:TargetWaitError|undefined;
  const expired=()=>budget.expired;
  let sourceFailure:{error:unknown}|undefined;try{const sampled=await polling.run(async()=>{
    const reusable=reusableLocatorObservation(initial,{appId:options.appId,completeTree});
    let observation:Observation;
    try{observation=reusable?initial!:await read();}catch(error){if(lastFailure&&expired()&&(error as {code?:string}).code==='TIMEOUT')throw lastFailure;throw error;}initial=undefined;
    const detail=(locator:LocatorExpression,reason:TargetWaitDiagnostic['reason'],candidates:Element[]=[],extra:Partial<TargetWaitDiagnostic>={}):TargetWaitDiagnostic=>({reason,locator:structuredClone(locator),observationId:observation.id,candidateRefs:candidates.slice(0,16).map(element=>element.id),...(observation.treeComplete===undefined?{}:{treeComplete:observation.treeComplete}),...extra});
    if(options.appId&&observation.appId!==options.appId)throw new TargetWaitError(`Foreground App changed: expected ${options.appId}, observed ${observation.appId||'(unknown)'}. No action dispatched.`,detail(locators[0]!,'foreground_changed',[],{expectedAppId:options.appId,actualAppId:observation.appId,treeError:observation.treeError}));
    if(observation.treeError){
      if(observation.treeErrorCode==='HELPER_CONNECTION_CLOSED')throw new TargetWaitError('Tree connection closed; recover the owned device transport before retrying.',detail(locators[0]!,'tree_unavailable',[],{treeError:observation.treeError}));
      last=[];lastObservation=undefined;
      lastFailure=new TargetWaitError('Tree unavailable within wait budget: '+observation.treeError,detail(locators[0]!,'tree_unavailable',[],{treeError:observation.treeError}));
      return{state:'pending',value:undefined} as const;
    }
    const targets=locators.map((locator,index)=>{
      let scopeMissing=false;let candidates:Element[];
      try{candidates=locateObservation(observation,locator);}catch(error){if(error instanceof LocatorScopeMissingError){candidates=[];scopeMissing=true;}else throw error;}
      if(candidates.length>1)throw new TargetWaitError('Locator is ambiguous; narrow it before acting.',detail(locator,'ambiguous',candidates));
      const element=candidates[0],geometry=element&&options.actionable?targetGeometry(element,observation,options.interaction):undefined,previous=last[index];
      let stable=Boolean(previous&&element&&element.bounds.every((value,axis)=>Math.abs(value-previous.bounds[axis]!)<2)&&['nativeId','resourceId','text','description','className','packageName'].every(key=>element[key as keyof Element]===previous[key as keyof Element]));
      if(element&&previous&&lastObservation&&observation.treeSource==='vilox-wda'&&options.interaction==='touch')try{stable=resolveFresh(previous,lastObservation,observation,'touch').id===element.id;}catch(error){if(!(error instanceof ActionRejectedError))throw error;stable=false;}
      // A native Driver will read again and verify native identity, geometry
      // and occlusion immediately before dispatch. That second read replaces
      // the core's duplicate stabilization read; unverified Drivers keep both.
      const ready=Boolean(element&&element.visible!==false&&(!options.actionable||(geometry?.rect&&(stable||options.nativeRevalidation&&element.nativeId))));
      const reason:TargetWaitDiagnostic['reason']=!element?(scopeMissing?'scope_missing':'not_found'):element.visible===false?'hidden':geometry?.reason??(ready?'deadline':'unstable');
      return{element,ready,reason,diagnostic:detail(locator,reason,candidates,{...(geometry?.blockerIds?{blockerRefs:geometry.blockerIds}:{})})};
    });
    const target=targets.find(target=>!target.ready)??targets[0]!;
    lastFailure=new TargetWaitError(`Timed out waiting for a unique stable target: ${target.reason}${target.diagnostic.blockerRefs?.length?'; blocked by '+target.diagnostic.blockerRefs.join(','):''}. No action dispatched.`,target.diagnostic);
    if(targets.every(target=>target.ready))return{state:'matched',value:{elements:targets.map(target=>target.element!),observation}} as const;
    last=targets.map(target=>target.element);lastObservation=observation;return{state:'pending',value:undefined} as const;
  });if(sampled.reason==='matched'&&sampled.value)return sampled.value;
  if(lastFailure){lastFailure.diagnostic.polling=polling.summary();throw lastFailure;}throw new BudgetExceededError('Locator target observation',options.timeoutMs);
  }catch(error){sourceFailure={error};if(error instanceof TargetWaitError)error.diagnostic.polling=polling.summary();throw error;}finally{try{await options.onWait?.(polling.summary());}catch(error){if(sourceFailure)throw new AggregateError([sourceFailure.error,error],'Target wait failed and its diagnostics could not be persisted',{cause:sourceFailure.error});throw error;}}
}
export async function waitForLocator(read:()=>Promise<Observation>,locator:LocatorExpression,options:LocatorWaitOptions){
  const result=await waitForLocators(read,[locator],options);return{element:result.elements[0]!,observation:result.observation};
}

export function suggestLocator(element:Element,elements:Element[]):LocatorExpression|undefined{
  for(const key of ['resourceId','description','text'] as const){if(!element[key])continue;const candidate={[key]:element[key]};if(locate(elements,candidate).length===1)return candidate;}
  const candidate={resourceId:element.resourceId||undefined,text:element.text||undefined,description:element.description||undefined,className:element.className||undefined};
  if(Object.values(candidate).some(Boolean)&&locate(elements,candidate).length===1)return candidate;
  const byId=new Map(elements.map(item=>[item.id,item])),chain:LocatorIdentity[]=[];const seen=new Set<string>();let parent=element.parentId;
  while(parent&&chain.length<8&&!seen.has(parent)){seen.add(parent);const node=byId.get(parent);if(!node)break;
    const scope=Object.fromEntries(Object.entries({resourceId:node.resourceId,text:node.text,description:node.description,className:node.className}).filter(([,value])=>Boolean(value))) as LocatorIdentity;
    chain.unshift(scope);parent=node.parentId;
    for(let start=0;start<chain.length;start++){const scoped={...candidate,within:chain.slice(start)};try{if(locate(elements,scoped).length===1)return scoped;}catch{}}
  }
  return undefined;
}
