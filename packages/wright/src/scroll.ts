import {ActionRejectedError,inside,isKeyboard,scrollRect,targetGeometry,targetRect} from '@vilox/device/integration';
import type {Action,Element,Observation} from '@vilox/device/protocol';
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
export function scrollContainer(observation:Observation,selector:LocatorExpression,target?:Element,explicit?:LocatorExpression,direction='up'):Element{
  const horizontal=direction==='left'||direction==='right',region=(element:Element)=>scrollRect(element,observation,horizontal);
  let candidates:Element[];
  if(explicit){
    candidates=locateObservation(observation,explicit);
    if(candidates.length!==1)throw new ActionRejectedError('Scroll container is missing or ambiguous');
    if(target&&!inside(target,candidates[0]!,observation.elements))throw new ActionRejectedError('Scroll target is outside the selected container');
  }else if(target){
    const byId=new Map(observation.elements.map(element=>[element.id,element])),seen=new Set<string>();let parent=target.parentId;candidates=[];
    while(parent&&!seen.has(parent)){seen.add(parent);const node=byId.get(parent);if(!node)break;if(node.scrollable===true&&region(node)){candidates=[node];break;}parent=node.parentId;}
  }else{
    const scope=scopeOf(selector),roots=scope?locateObservation(observation,scope):undefined;
    if(roots&&roots.length!==1)throw new ActionRejectedError('Scroll Locator scope is missing or ambiguous');
    candidates=applicationElements(observation).filter(element=>element.scrollable===true&&element.role!=='textbox'&&element.editable!==true&&(!roots||element.id===roots[0]!.id||inside(element,roots[0]!,observation.elements))&&region(element));
  }
  if(candidates.length!==1)throw new ActionRejectedError('Select one scroll container for this Locator; no gesture dispatched');
  if(!region(candidates[0]!))throw new ActionRejectedError('Scroll container is hidden, occluded or has no drag region');
  return candidates[0]!;
}

export function scrollTargetVisible(element:Element,observation:Observation){
 const visible=targetRect({...element,enabled:true},observation);if(!visible)return false;
 const raw=element.rawBounds??element.bounds;let width=Math.min(raw[2]-raw[0],observation.width),height=Math.min(raw[3]-raw[1],observation.height);
 const byId=new Map(observation.elements.map(item=>[item.id,item])),seen=new Set<string>();let parent=element.parentId;
 while(parent&&!seen.has(parent)){seen.add(parent);const node=byId.get(parent);if(!node)break;if(node.scrollable){width=Math.min(width,node.bounds[2]-node.bounds[0]);height=Math.min(height,node.bounds[3]-node.bounds[1]);}parent=node.parentId;}
 return visible[2]-visible[0]>=width-2&&visible[3]-visible[1]>=height-2;
}

/** Reveal only a geometrically clipped target inside its observed scroll owner. */
export function actionScroll(observation:Observation,selector:LocatorExpression,target:Element):Extract<Action,{type:'scroll'}>|undefined{
 if(target.enabled===false||targetRect(target,observation))return;
 const raw=target.rawBounds??target.bounds;
 if(raw[2]<=raw[0]||raw[3]<=raw[1])return;
 for(const direction of ['up','left'] as const){
  let container:Element;
  try{container=scrollContainer(observation,selector,target,undefined,direction);}catch(error){if(error instanceof ActionRejectedError)continue;throw error;}
  const geometry=targetGeometry(container,observation),viewport=geometry.rect;if(!viewport)continue;
  if(geometry.blockerIds?.some(id=>!isKeyboard(observation.elements.find(element=>element.id===id)!)))return;
  const axis=direction==='up'?1:0;
  if(raw[axis+2]!>viewport[axis]!+2&&raw[axis]!<viewport[axis+2]!-2)continue;
  return{type:'scroll',observationId:observation.id,elementId:container.id,...scrollAdjustment(container,target,observation,direction),durationMs:350};
 }
}

/** Once found, centre the target with a short correction instead of another full-page fling. */
export function scrollAdjustment(container:Element,target:Element|undefined,observation:Observation,direction:Extract<Action,{type:'scroll'}>['direction']):Pick<Extract<Action,{type:'scroll'}>,'direction'|'distance'>{
 if(!target)return{direction};
 const horizontal=direction==='left'||direction==='right',region=scrollRect(container,observation,horizontal),viewport=targetRect(container,observation);
 if(!region||!viewport)throw new ActionRejectedError('Scroll container has no usable viewport');
 const axis=horizontal?0:1,raw=target.rawBounds??target.bounds,delta=(raw[axis]!+raw[axis+2]!-viewport[axis]!-viewport[axis+2]!)/2;
 if(Math.abs(delta)<2)throw new ActionRejectedError('Target is occluded and cannot be exposed by scrolling this container');
 return{direction:horizontal?(delta>0?'left':'right'):(delta>0?'up':'down'),distance:Math.max(.04,Math.min(.64,Math.abs(delta)/(region[axis+2]!-region[axis]!)))};
}
