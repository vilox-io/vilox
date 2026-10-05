import type {Element,Observation} from './contracts.js';
import {bytesHash,stableJson} from './identity.js';

export type ObservationDelta=Omit<Observation,'elements'|'tree'|'screenshot'> & {
  kind:'full'|'delta';baseObservationId?:string;idMap:Record<string,string>;order:string[];
  added:Element[];removed:string[];changed:Element[];unchanged:number;
  screenshotChanged:boolean;hasScreenshot:boolean;screenshot?:string;reason?:string;
};
const screenKey=(o:Observation)=>stableJson({device:o.deviceId,app:o.appId,width:o.width,height:o.height,rotation:o.rotation,scope:o.treeScope,source:o.treeSource});
/** Observation-local element IDs are never presumed stable across captures. */
function key(element:Element){return element.nativeId?stableJson([element.packageName,element.windowId,element.nativeId]):undefined;}
function identityMap(elements:Element[]){
  const result=new Map<string,Element>();for(const element of elements){const identity=key(element);if(!identity||result.has(identity))return;result.set(identity,element);}return result;
}
function comparable(element:Element,elements:Map<string,Element>){
  const {id,parentId,...facts}=element;
  const parent=parentId?elements.get(parentId):undefined;
  return stableJson({...facts,parent:parent?key(parent):parentId});
}
export function diffObservation(previous:Observation|undefined,current:Observation):ObservationDelta{
  const {elements,tree,screenshot,...metadata}=current;
  const screenshotChanged=screenshot!==undefined&&(previous?.screenshot===undefined||bytesHash(Buffer.from(screenshot,'base64'))!==bytesHash(Buffer.from(previous.screenshot,'base64')));
  const base={...metadata,treeComplete:current.treeComplete===true&&!current.treeError,hasScreenshot:screenshot!==undefined,screenshotChanged,order:elements.map(element=>element.id),...(screenshotChanged?{screenshot}:{})};
  const full=(reason:string):ObservationDelta=>({...base,kind:'full',added:elements,removed:[],changed:[],unchanged:0,idMap:{},reason,...(screenshot?{screenshot}:{})});
  if(!previous)return full('No baseline');
  if(screenKey(previous)!==screenKey(current))return full('Observation context changed');
  if(previous.treeError||current.treeError||previous.treeComplete!==true||current.treeComplete!==true)return full('An incomplete scope cannot establish removals');
  const before=identityMap(previous.elements),after=identityMap(current.elements);
  if(!before||!after)return full('Native identities are absent or ambiguous');
  const beforeIds=new Map(previous.elements.map(e=>[e.id,e])),afterIds=new Map(current.elements.map(e=>[e.id,e]));
  const added:Element[]=[],changed:Element[]=[],removed:string[]=[],idMap:Record<string,string>={};let unchanged=0;
  for(const [identity,element] of after){const old=before.get(identity);if(!old)added.push(element);else{idMap[old.id]=element.id;if(comparable(old,beforeIds)!==comparable(element,afterIds))changed.push(element);else unchanged++;}}
  for(const [identity,element] of before)if(!after.has(identity))removed.push(element.id);
  return{...base,kind:'delta',baseObservationId:previous.id,idMap,added,changed,removed,unchanged};
}

/** Reconstruct a current frame without retaining stale element IDs or screenshot bytes. */
export function applyObservationDelta(previous:Observation|undefined,delta:ObservationDelta):Observation{
  const {kind,baseObservationId,idMap,order,added,removed,changed,unchanged,screenshotChanged,hasScreenshot,screenshot,reason,...metadata}=delta;
  const nodes=new Map<string,Element>();
  if(kind==='delta'){
    if(!previous||previous.id!==baseObservationId||previous.treeComplete!==true||screenKey(previous)!==screenKey({...metadata,elements:[],tree:''}))throw new Error('Observation delta baseline is missing, incomplete or belongs to another context');
    const removedIds=new Set(removed);
    for(const old of previous.elements){if(removedIds.has(old.id))continue;const id=idMap[old.id];if(!id)throw new Error('Delta is missing a surviving element identity');nodes.set(id,{...old,id,...(old.parentId?{parentId:idMap[old.parentId]}:{})});}
  }
  for(const element of [...added,...changed])nodes.set(element.id,element);
  if(new Set(order).size!==order.length||nodes.size!==order.length||order.some(id=>!nodes.has(id)))throw new Error('Delta node inventory is incomplete');
  const elements=order.map(id=>nodes.get(id)!);
  const pixels=hasScreenshot?(screenshot??(!screenshotChanged?previous?.screenshot:undefined)):undefined;
  if(hasScreenshot&&!pixels)throw new Error('Delta screenshot baseline is unavailable');
  return{...metadata,elements,tree:JSON.stringify({elements}),treeFormat:'json',...(pixels?{screenshot:pixels}:{})};
}
