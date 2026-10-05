import {ActionRejectedError,inside,scrollRect} from '@vela/device/integration';
import type {Element,Observation} from '@vela/device/protocol';
import {applicationElements,locateObservation,type LocatorExpression} from './locator.js';

function scopeOf(locator:LocatorExpression):LocatorExpression|undefined{
  if('kind'in locator){
    if(locator.kind==='descendant'){const inner=scopeOf(locator.locator);return inner?{kind:'descendant',ancestor:locator.ancestor,locator:inner}:locator.ancestor;}
    if(locator.kind==='filter'||locator.kind==='nth')return scopeOf(locator.locator);
    return;
  }
  if(!locator.within)return;
  const parents=Array.isArray(locator.within)?locator.within:[locator.within];
  return{...parents.at(-1)!,...(parents.length>1?{within:parents.slice(0,-1)}:{})};
}

/** Choose a proven scroll owner, never a screen-centre gesture or first-match guess. */
export function scrollContainer(observation:Observation,selector:LocatorExpression,target?:Element,explicit?:LocatorExpression):Element{
  let candidates:Element[];
  if(explicit){
    candidates=locateObservation(observation,explicit);
    if(candidates.length!==1)throw new ActionRejectedError('Scroll container is missing or ambiguous');
    if(target&&!inside(target,candidates[0]!,observation.elements))throw new ActionRejectedError('Scroll target is outside the selected container');
  }else if(target){
    const byId=new Map(observation.elements.map(element=>[element.id,element])),seen=new Set<string>();let parent=target.parentId;candidates=[];
    while(parent&&!seen.has(parent)){seen.add(parent);const node=byId.get(parent);if(!node)break;if(node.scrollable===true&&scrollRect(node,observation)){candidates=[node];break;}parent=node.parentId;}
  }else{
    const scope=scopeOf(selector),roots=scope?locateObservation(observation,scope):undefined;
    if(roots&&roots.length!==1)throw new ActionRejectedError('Scroll Locator scope is missing or ambiguous');
    candidates=applicationElements(observation).filter(element=>element.scrollable===true&&element.role!=='textbox'&&element.editable!==true&&(!roots||element.id===roots[0]!.id||inside(element,roots[0]!,observation.elements))&&scrollRect(element,observation));
  }
  if(candidates.length!==1)throw new ActionRejectedError('Select one scroll container for this Locator; no gesture dispatched');
  if(!scrollRect(candidates[0]!,observation))throw new ActionRejectedError('Scroll container is hidden, occluded or has no drag region');
  return candidates[0]!;
}
