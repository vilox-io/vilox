import {z} from 'zod';
import type {Element,Observation} from '@vilox/device/protocol';
import {LocatorSchema,locateObservation,suggestLocator,applicationElements,type LocatorExpression} from './locator.js';
import type {ExplorationAction} from './contracts.js';

const identity=z.object({resourceId:z.string(),className:z.string(),role:z.string().optional(),text:z.string(),description:z.string(),textAvailable:z.boolean().optional(),placeholder:z.string().optional(),hint:z.string().optional(),stateDescription:z.string().optional(),errorText:z.string().optional(),paneTitle:z.string().optional(),heading:z.boolean().optional(),packageName:z.string().optional(),enabled:z.boolean().optional(),visible:z.boolean().optional(),selected:z.boolean().optional(),checked:z.boolean().optional(),checkable:z.boolean().optional(),focused:z.boolean().optional(),editable:z.boolean().optional(),clickable:z.boolean(),scrollable:z.boolean().optional(),windowType:z.number().optional()}).strict();
const anchor=z.object({locator:LocatorSchema,present:z.boolean(),identity:identity.optional(),ancestors:z.array(identity).max(32)}).strict();
export const SemanticReplaySchema=z.object({appId:z.string(),treeScope:z.string().optional(),target:anchor,destination:anchor.optional(),before:z.array(anchor).min(1).max(128),after:z.array(anchor).min(1).max(128)}).strict();
export type SemanticReplay=z.infer<typeof SemanticReplaySchema>;
function nodeIdentity(node:Element){return Object.fromEntries(Object.keys(identity.shape).map(key=>[key,node[key as keyof Element]])) as z.infer<typeof identity>;}
function ancestry(observation:Observation,node:Element){const result:ReturnType<typeof nodeIdentity>[]=[],seen=new Set<string>(),byId=new Map(observation.elements.map(item=>[item.id,item]));let parent=node.parentId;while(parent){if(seen.has(parent)||result.length>=32)throw Error('Replay target has invalid ancestry');seen.add(parent);const found=byId.get(parent);if(!found)throw Error('Replay target ancestry is incomplete');result.push(nodeIdentity(found));parent=found.parentId;}return result;}
function makeAnchor(observation:Observation,node:Element){
  if(node.password||node.textAvailable===false)return;
  const locator=suggestLocator(node,applicationElements(observation));if(!locator)return;
  return{locator,present:true,identity:nodeIdentity(node),ancestors:ancestry(observation,node)};
}
function single(observation:Observation,selector:LocatorExpression){const nodes=locateObservation(observation,selector);return nodes.length===1?nodes[0]:undefined;}
function semanticGroups(observation:Observation){
  const groups=new Map<string,Element[]>();
  for(const node of applicationElements(observation)){const signature=JSON.stringify({identity:nodeIdentity(node),ancestors:ancestry(observation,node)}),members=groups.get(signature)??[];members.push(node);groups.set(signature,members);}
  return groups;
}
const absent=(value:SemanticReplay['target']):SemanticReplay['target']=>({...value,present:false,identity:undefined,ancestors:[]});
/** Capture every observed semantic change in the complete App scope. A persistent button
 * is not a result. Changes without exact, unique anchors cannot authorize relaxed replay.
 * Bounds/order/element IDs are excluded; no model or heuristic labels a change irrelevant. */
export function recordSemanticReplay(action:ExplorationAction,before:Observation,after:Observation):SemanticReplay|undefined{
  if(!('selector'in action)||before.treeComplete!==true||after.treeComplete!==true||before.treeError||after.treeError||before.appId!==after.appId||before.treeScope!==after.treeScope)return;
  try{
    const element=single(before,action.selector),target=element&&makeAnchor(before,element);if(!target)return;
    const destination=action.type==='drag'?(()=>{const node=single(before,action.target);return node&&makeAnchor(before,node);})():undefined;if(action.type==='drag'&&!destination)return;
    const beforeGroups=semanticGroups(before),afterGroups=semanticGroups(after),pre=new Map<string,SemanticReplay['target']>(),post=new Map<string,SemanticReplay['target']>();
    const add=(map:typeof pre,value:SemanticReplay['target'])=>{map.set(JSON.stringify(value),value);if(map.size>128)throw Error('Semantic result has too many anchors');};
    for(const [signature,nodes] of beforeGroups){
      if(nodes.length===(afterGroups.get(signature)?.length??0))continue;
      for(const node of nodes){
        const source=makeAnchor(before,node);if(!source)return;add(pre,source);
        const matches=locateObservation(after,source.locator);
        if(matches.length>1)return;
        if(!matches.length)add(post,absent(source));else{const result=makeAnchor(after,matches[0]!);if(!result)return;add(post,result);}
      }
    }
    for(const [signature,nodes] of afterGroups){
      if(nodes.length===(beforeGroups.get(signature)?.length??0))continue;
      for(const node of nodes){
        const result=makeAnchor(after,node);if(!result)return;add(post,result);
        const matches=locateObservation(before,result.locator);
        if(matches.length>1)return;
        if(!matches.length)add(pre,absent(result));else{const source=makeAnchor(before,matches[0]!);if(!source)return;add(pre,source);}
      }
    }
    if(!pre.size||!post.size)return;
    return SemanticReplaySchema.parse({appId:before.appId,treeScope:before.treeScope,target,destination,before:[...pre.values()],after:[...post.values()]});
  }catch{return;}
}
function matchesAnchor(observation:Observation,expected:SemanticReplay['target']){
  const nodes=locateObservation(observation,expected.locator);
  if(!expected.present)return observation.treeComplete===true&&nodes.length===0;
  if(nodes.length!==1)return false;
  const node=nodes[0]!;
  return JSON.stringify(nodeIdentity(node))===JSON.stringify(expected.identity)&&JSON.stringify(ancestry(observation,node))===JSON.stringify(expected.ancestors);
}
export function verifySemanticReplay(replay:SemanticReplay,observation:Observation,phase:'before'|'after'):boolean{
  if(observation.appId!==replay.appId||observation.treeScope!==replay.treeScope||observation.treeError||observation.treeComplete!==true)return false;
  try{return(phase==='before'?[replay.target,...(replay.destination?[replay.destination]:[]),...replay.before]:replay.after).every(expected=>matchesAnchor(observation,expected));}catch{return false;}
}
export function semanticReplayAction(action:ExplorationAction,replay:SemanticReplay):ExplorationAction{
  if(!('selector'in action))throw Error('Semantic replay requires a bound Locator action');
  return{...action,selector:replay.target.locator,...(action.type==='drag'?{target:replay.destination!.locator}:{})} as ExplorationAction;
}
