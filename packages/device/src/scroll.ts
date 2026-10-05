import type {Action,Element,Observation} from './contracts.js';
import {ActionRejectedError} from './errors.js';
import {resolveFresh} from './target.js';
import {inside,targetRect} from './viewport.js';

/** A vertical drag must stay in its container, outside nested scrolling surfaces. */
export function scrollRect(container:Element,observation:Observation):Element['bounds']|undefined{
  if(container.scrollable!==true)return;
  const visible=targetRect(container,observation);if(!visible)return;
  let regions=[visible];
  for(const child of observation.elements.filter(element=>element.scrollable===true&&element.visible!==false&&inside(element,container,observation.elements))){
    regions=regions.flatMap(rect=>{
      const cut=[Math.max(rect[0],child.bounds[0]),Math.max(rect[1],child.bounds[1]),Math.min(rect[2],child.bounds[2]),Math.min(rect[3],child.bounds[3])];
      if(cut[2]!<=cut[0]!||cut[3]!<=cut[1]!)return[rect];
      return[[rect[0],rect[1],rect[2],cut[1]],[rect[0],cut[3],rect[2],rect[3]],[rect[0],cut[1],cut[0],cut[3]],[cut[2],cut[1],rect[2],cut[3]]] as Element['bounds'][];
    }).filter(rect=>rect[2]-rect[0]>=12&&rect[3]-rect[1]>=40);
    if(regions.length>256)return;
  }
  return regions.filter(rect=>rect[2]-rect[0]>=12&&rect[3]-rect[1]>=40).sort((a,b)=>(b[3]-b[1])-(a[3]-a[1])||(b[2]-b[0])-(a[2]-a[0]))[0];
}

export function resolveScroll(action:Extract<Action,{type:'scroll'}>,previous:Observation,fresh:Observation):Extract<Action,{type:'swipe'}>{
  const original=previous.elements.find(element=>element.id===action.elementId);
  if(!original)throw new ActionRejectedError('Unknown scroll container');
  const current=resolveFresh(original,previous,fresh),rect=scrollRect(current,fresh);
  if(!rect)throw new ActionRejectedError('Scroll container has no unobstructed drag region');
  const x=(rect[0]+rect[2])/2/fresh.width,top=(rect[1]+(rect[3]-rect[1])*.18)/fresh.height,bottom=(rect[1]+(rect[3]-rect[1])*.82)/fresh.height;
  return{type:'swipe',observationId:fresh.id,fromX:x,toX:x,fromY:action.direction==='up'?bottom:top,toY:action.direction==='up'?top:bottom,durationMs:action.durationMs};
}
