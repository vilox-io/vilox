import {z} from 'zod';
import type {Element,Observation} from './contracts.js';
import {targetRect,targetGeometry,inside} from './viewport.js';
import {ActionRejectedError,TargetChangedError} from './errors.js';
import {deviceRoles} from './roles.js';
import {isDeepStrictEqual} from 'node:util';

const identity={resourceId:z.string().min(1).optional(),text:z.string().min(1).optional(),description:z.string().min(1).optional(),className:z.string().min(1).optional(),role:z.enum(deviceRoles).optional()};
export const NativeSelectorIdentitySchema=z.object(identity).strict().refine(value=>Object.values(value).some(item=>item!==undefined),'Native selector requires an identity');
export type NativeSelectorIdentity=z.infer<typeof NativeSelectorIdentitySchema>;
export const NativeSelectorSchema=z.object({...identity,within:z.union([NativeSelectorIdentitySchema,z.array(NativeSelectorIdentitySchema).min(1).max(8)]).optional()}).strict()
  .refine(value=>Object.entries(value).some(([key,item])=>key!=='within'&&item!==undefined),'Native selector requires an identity');
export type NativeSelector=z.infer<typeof NativeSelectorSchema>;

function matches(element:Element,selector:NativeSelectorIdentity){return Object.entries(selector).every(([key,value])=>value===undefined||element[key as keyof Element]===value);}
export function selectNativeElements(elements:Element[],selector:NativeSelector):Element[]{
  const {within,...target}=selector;let scope:Element|undefined;
  for(const candidate of within?(Array.isArray(within)?within:[within]):[]){
    const found=elements.filter(element=>matches(element,candidate)&&(!scope||inside(element,scope,elements)));
    if(found.length!==1)return [];
    scope=found[0];
  }
  return elements.filter(element=>matches(element,target)&&(!scope||inside(element,scope,elements)));
}
export function nativeSelectorFor(element:Element):NativeSelector{
  const candidates:NativeSelector[]=[
    ...(element.resourceId?[{resourceId:element.resourceId,className:element.className}]:[]),
    ...(element.description?[{description:element.description,className:element.className}]:[]),
    ...(element.text?[{text:element.text,className:element.className}]:[]),
    {className:element.className,resourceId:element.resourceId||undefined,text:element.text||undefined,description:element.description||undefined},
  ];
  return NativeSelectorSchema.parse(candidates.find(candidate=>Object.values(candidate).some(Boolean))!);
}
export function resolveFresh(target:Element,previous:Observation,fresh:Observation){
  if(fresh.treeError||fresh.treeErrorCode||fresh.deviceId!==previous.deviceId||!fresh.appId||fresh.appId!==previous.appId||fresh.width!==previous.width||fresh.height!==previous.height||fresh.rotation!==previous.rotation)throw new ActionRejectedError('Screen context changed; observe again');
  const lineage=(element:Element,observation:Observation)=>{
    const byId=new Map(observation.elements.map(node=>[node.id,node])),seen=new Set<string>(),parents=[];
    let parent=element.parentId;
    while(parent){
      if(seen.has(parent)||!byId.has(parent))throw new TargetChangedError('Target ancestry is incomplete');
      seen.add(parent);const node=byId.get(parent)!;
      parents.push({nativeId:node.nativeId,resourceId:node.resourceId,text:node.text,description:node.description,className:node.className,packageName:node.packageName});
      parent=node.parentId;
    }
    return parents;
  };
  const parents=lineage(target,previous);
  const identity={resourceId:target.resourceId,text:target.text,description:target.description,className:target.className};
  const matches=fresh.elements.filter(element=>Object.entries(identity).every(([key,value])=>element[key as keyof Element]===value)&&element.nativeId===target.nativeId&&element.packageName===target.packageName&&isDeepStrictEqual(lineage(element,fresh),parents));
  const exact=matches.filter(element=>element.bounds.every((value,index)=>Math.abs(value-target.bounds[index]!)<5)&&['checked','selected'].every(state=>target[state as 'checked'|'selected']===undefined||element[state as 'checked'|'selected']===target[state as 'checked'|'selected']));
  if(exact.length!==1||!targetRect(exact[0]!,fresh))throw new TargetChangedError('Target moved or is ambiguous, disabled or hidden',{
    observationId:fresh.id,previousObservationId:previous.id,elementId:target.id,
    candidates:fresh.elements.filter(element=>element.resourceId===target.resourceId&&element.className===target.className).slice(0,16).map(element=>({elementId:element.id,nativeId:element.nativeId,bounds:element.bounds,identityMatched:matches.includes(element),ancestryMatched:isDeepStrictEqual(lineage(element,fresh),parents),stateMatched:['checked','selected'].every(state=>target[state as 'checked'|'selected']===undefined||element[state as 'checked'|'selected']===target[state as 'checked'|'selected']),geometry:targetGeometry(element,fresh)})),
  });
  return exact[0]!;
}
