import type {Action,Element,Observation} from './contracts.js';
import {selectElements,SelectorScopeMissingError,type Selector} from './locator.js';
import {targetRect,inside} from './viewport.js';
import {ActionRejectedError} from './errors.js';
export interface ScrollOptions {container:Selector;direction:'up'|'down'|'left'|'right';maxSwipes:number;timeoutMs:number;cancelled?:()=>boolean;progress?:(data:unknown)=>Promise<void>}
/** Scroll only a selected container. Never click the found target or replay a failed gesture. */
export async function scrollToTarget(read:()=>Promise<Observation>,act:(a:Action,o:Observation)=>Promise<unknown>,selector:Selector,options:ScrollOptions){
 const deadline=performance.now()+options.timeoutMs;let context:Observation|undefined,last:Element|undefined,swipes=0,previous='',unchanged=0;
 while(true){
  if(options.cancelled?.())throw new ActionRejectedError('Scroll cancelled');
  const obs=await read();if(performance.now()>=deadline)throw new ActionRejectedError('Scroll deadline exceeded');
  if(obs.treeError||!obs.appId)throw new ActionRejectedError('Scroll requires a current tree');
  if(context&&(obs.appId!==context.appId||obs.deviceId!==context.deviceId||obs.width!==context.width||obs.height!==context.height))throw new ActionRejectedError('Scroll context changed');context??=obs;
  const containers=selectElements(obs.elements,options.container);if(containers.length!==1)throw new ActionRejectedError('Scroll container missing or ambiguous');const container=containers[0]!;
  const bounds=targetRect(container,obs);if(!bounds)throw new ActionRejectedError('Scroll container is hidden or occluded');
  let matches:Element[];try{matches=selectElements(obs.elements,selector).filter(e=>inside(e,container,obs.elements));}catch(e){if(e instanceof SelectorScopeMissingError)matches=[];else throw e;}
  if(matches.length>1)throw new ActionRejectedError('Scroll target ambiguous');
  const found=matches[0];if(found?.enabled===false)throw new ActionRejectedError('Scroll target is disabled');if(found&&targetRect(found,obs)){
   if(last&&last.text===found.text&&last.resourceId===found.resourceId&&last.bounds.every((v,i)=>Math.abs(v-found.bounds[i]!)<2))return{element:found,observation:obs,swipes};
   last=found;await new Promise(r=>setTimeout(r,100));continue;
  }
  last=undefined;if(swipes>=options.maxSwipes)throw new ActionRejectedError('Scroll limit reached without target');
  if(!container.scrollable&&!/ScrollView|RecyclerView|Table|CollectionView/.test(container.className))throw new ActionRejectedError('Selected container has no scrolling capability');
  const signature=JSON.stringify(obs.elements.filter(e=>inside(e,container,obs.elements)).map(e=>[e.resourceId,e.text,e.description,e.bounds,e.visible]));
  unchanged=signature===previous?unchanged+1:0;previous=signature;if(unchanged>=2)throw new ActionRejectedError('Scroll made no observable progress; target not found');
  const [x1,y1,x2,y2]=bounds,cx=(x1+x2)/2,cy=(y1+y2)/2,dx=(x2-x1)*.3,dy=(y2-y1)*.3;
  const direction=options.direction;const a=direction==='up'?[cx,cy+dy,cx,cy-dy]:direction==='down'?[cx,cy-dy,cx,cy+dy]:direction==='left'?[cx+dx,cy,cx-dx,cy]:[cx-dx,cy,cx+dx,cy];
  if(options.cancelled?.()||performance.now()>=deadline)throw new ActionRejectedError('Scroll cancelled or timed out');
  await act({type:'swipe',observationId:obs.id,fromX:a[0]!/obs.width,fromY:a[1]!/obs.height,toX:a[2]!/obs.width,toY:a[3]!/obs.height,durationMs:350},obs);swipes++;
  await options.progress?.({swipes,container:options.container,direction});
  await new Promise(r=>setTimeout(r,150));
 }
}
