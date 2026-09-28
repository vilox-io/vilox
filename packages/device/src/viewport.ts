import type {Element,Observation} from './contracts.js';
type Rect=Element['bounds'];
const intersect=(a:Rect,b:Rect):Rect=>[Math.max(a[0],b[0]),Math.max(a[1],b[1]),Math.min(a[2],b[2]),Math.min(a[3],b[3])];
const area=(r:Rect)=>Math.max(0,r[2]-r[0])*Math.max(0,r[3]-r[1]);
export const isKeyboard=(e:Element)=>e.windowType===2||e.className==='Keyboard';
export function keyboardVisible(obs:Observation){return obs.elements.some(e=>isKeyboard(e)&&e.visible!==false&&area(intersect(e.bounds,[0,0,obs.width,obs.height]))>0)}
/** Conservative hit region: clip to the viewport, exclude known keyboards and unrelated interactive targets. */
export function targetRect(element:Element,obs:Pick<Observation,'elements'|'width'|'height'|'visibilityModel'>):Rect|undefined{
 if(element.enabled===false||element.visible===false)return;
 let rect=intersect(element.bounds,[0,0,obs.width,obs.height]);const byId=new Map(obs.elements.map(e=>[e.id,e]));const seen=new Set<string>();let parent=element.parentId;
 let inKeyboard=isKeyboard(element);
 while(parent&&!seen.has(parent)){seen.add(parent);const p=byId.get(parent);if(!p)break;if(p.visible===false&&obs.visibilityModel!=='per-node')return;if(isKeyboard(p))inKeyboard=true;if(p.scrollable||/ScrollView|RecyclerView|Table|CollectionView/.test(p.className))rect=intersect(rect,p.bounds);parent=p.parentId;}
 if(area(rect)<4)return;
 let regions=[rect];
 const sharesBranch=(candidate:Element)=>{
  if(seen.has(candidate.id))return true;
  let key=candidate.parentId;const visited=new Set<string>();
  while(key&&!visited.has(key)){if(key===element.id)return true;visited.add(key);key=byId.get(key)?.parentId;}
  return false;
 };
 const behindTarget=(candidate:Element)=>candidate.windowId!==undefined&&element.windowId!==undefined&&candidate.windowId!==element.windowId&&candidate.windowLayer!==undefined&&element.windowLayer!==undefined&&candidate.windowLayer<element.windowLayer||candidate.parentId!==undefined&&candidate.parentId===element.parentId&&candidate.drawingOrder!==undefined&&element.drawingOrder!==undefined&&candidate.drawingOrder<element.drawingOrder;
 const blockers=obs.elements.filter(e=>e.id!==element.id&&e.visible!==false&&(
  !inKeyboard&&isKeyboard(e)&&!behindTarget(e)||
  e.windowId!==undefined&&element.windowId!==undefined&&e.windowId!==element.windowId&&e.windowLayer!==undefined&&element.windowLayer!==undefined&&e.windowLayer>element.windowLayer&&!e.parentId||
  e.clickable&&e.enabled!==false&&!sharesBranch(e)&&!behindTarget(e)
 ));
 for(const keyboard of blockers){
  if(!regions.length)return;
  regions=regions.flatMap(r=>{const cut=intersect(r,keyboard.bounds);if(!area(cut))return[r];return[[r[0],r[1],r[2],cut[1]],[r[0],cut[3],r[2],r[3]],[r[0],cut[1],cut[0],cut[3]],[cut[2],cut[1],r[2],cut[3]]] as Rect[];}).filter(r=>area(r)>=4);
  if(regions.length>256)return;
 }
 return regions.sort((a,b)=>area(b)-area(a))[0];
}
export function inside(element:Element,container:Element,elements:Element[]){const byId=new Map(elements.map(e=>[e.id,e]));let parent=element.parentId;const seen=new Set<string>();while(parent&&!seen.has(parent)){if(parent===container.id)return true;seen.add(parent);parent=byId.get(parent)?.parentId;}return false;}
