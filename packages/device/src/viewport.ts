import type {Element,Observation} from './contracts.js';
type Rect=Element['bounds'];
const intersect=(a:Rect,b:Rect):Rect=>[Math.max(a[0],b[0]),Math.max(a[1],b[1]),Math.min(a[2],b[2]),Math.min(a[3],b[3])];
const area=(r:Rect)=>Math.max(0,r[2]-r[0])*Math.max(0,r[3]-r[1]);
export const isKeyboard=(e:Element)=>e.windowType===2||e.className==='Keyboard';
export function keyboardVisible(obs:Observation){return obs.elements.some(e=>isKeyboard(e)&&e.visible!==false&&area(intersect(e.bounds,[0,0,obs.width,obs.height]))>0)}
/** Clip layout geometry to the viewport and blockers; touch also excludes interactive descendants. */
export function targetRect(element:Element,obs:Pick<Observation,'elements'|'width'|'height'|'visibilityModel'>,interaction?:'touch'):Rect|undefined{
 return targetGeometry(element,obs,interaction).rect;
}
export interface TargetGeometry {rect?:Rect;reason?:'disabled'|'hidden'|'clipped'|'occluded'|'geometry_limit';blockerIds?:string[];}
/** Diagnostics use exactly the same geometry policy as dispatch, never a weaker hit test. */
export function targetGeometry(element:Element,obs:Pick<Observation,'elements'|'width'|'height'|'visibilityModel'>,interaction?:'touch'):TargetGeometry{
 if(element.enabled===false)return{reason:'disabled'};
 if(element.visible===false)return{reason:'hidden'};
 let rect=intersect(element.bounds,[0,0,obs.width,obs.height]);const byId=new Map(obs.elements.map(e=>[e.id,e]));const seen=new Set<string>();let parent=element.parentId;
 let inKeyboard=isKeyboard(element);
 while(parent&&!seen.has(parent)){seen.add(parent);const p=byId.get(parent);if(!p)break;if(p.visible===false&&obs.visibilityModel!=='per-node')return{reason:'hidden'};if(isKeyboard(p))inKeyboard=true;if(p.scrollable||/ScrollView|RecyclerView|Table|CollectionView/.test(p.className))rect=intersect(rect,p.bounds);parent=p.parentId;}
 if(area(rect)<4)return{reason:'clipped'};
 let regions=[rect];
 const descendant=(candidate:Element)=>{
  let key=candidate.parentId;const visited=new Set<string>();
  while(key&&!visited.has(key)){if(key===element.id)return true;visited.add(key);key=byId.get(key)?.parentId;}
  return false;
 };
 const behindTarget=(candidate:Element)=>{
  if(candidate.windowId!==undefined&&element.windowId!==undefined&&candidate.windowId!==element.windowId)
   return candidate.windowLayer!==undefined&&element.windowLayer!==undefined&&candidate.windowLayer<element.windowLayer;
  const path=(node:Element)=>{const result:Element[]=[];const visited=new Set<string>();let current:Element|undefined=node;
   while(current&&!visited.has(current.id)){visited.add(current.id);result.unshift(current);current=current.parentId?byId.get(current.parentId):undefined;}
   return result;};
  const a=path(candidate),b=path(element);let index=0;
  while(index<a.length&&index<b.length&&a[index]!.id===b[index]!.id)index++;
  if(index===0||index>=a.length||index>=b.length)return false;
  const left=a[index]!,right=b[index]!;
  if(left.zIndex!==undefined&&right.zIndex!==undefined&&left.zIndex!==right.zIndex)return left.zIndex<right.zIndex;
  return left.drawingOrder!==undefined&&right.drawingOrder!==undefined&&left.drawingOrder<right.drawingOrder;
 };
 const blockers=obs.elements.filter(e=>e.id!==element.id&&e.visible!==false&&(
  !inKeyboard&&isKeyboard(e)&&!behindTarget(e)||
  e.windowId!==undefined&&element.windowId!==undefined&&e.windowId!==element.windowId&&e.windowLayer!==undefined&&element.windowLayer!==undefined&&e.windowLayer>element.windowLayer&&!e.parentId||
  e.clickable&&e.enabled!==false&&!seen.has(e.id)&&(!descendant(e)||interaction==='touch')&&!behindTarget(e)
 ));
 const blockerIds:string[]=[];
 for(const keyboard of blockers){
  if(!regions.some(r=>area(intersect(r,keyboard.bounds))>0))continue;
  if(blockerIds.length<16)blockerIds.push(keyboard.id);
  regions=regions.flatMap(r=>{const cut=intersect(r,keyboard.bounds);if(!area(cut))return[r];return[[r[0],r[1],r[2],cut[1]],[r[0],cut[3],r[2],r[3]],[r[0],cut[1],cut[0],cut[3]],[cut[2],cut[1],r[2],cut[3]]] as Rect[];}).filter(r=>area(r)>=4);
  if(!regions.length)return{reason:'occluded',blockerIds};
  if(regions.length>256)return{reason:'geometry_limit',blockerIds};
 }
 if(interaction==='touch')regions=regions.filter(r=>{const x=Math.round((r[0]+r[2])/2),y=Math.round((r[1]+r[3])/2);return x>=r[0]&&x<r[2]&&y>=r[1]&&y<r[3];});
 if(!regions.length)return{reason:'occluded',blockerIds};
 return{rect:regions.sort((a,b)=>area(b)-area(a))[0],...(blockerIds.length?{blockerIds}:{})};
}
export function inside(element:Element,container:Element,elements:Element[]){const byId=new Map(elements.map(e=>[e.id,e]));let parent=element.parentId;const seen=new Set<string>();while(parent&&!seen.has(parent)){if(parent===container.id)return true;seen.add(parent);parent=byId.get(parent)?.parentId;}return false;}
