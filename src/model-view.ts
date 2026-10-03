import type {Element} from './contracts.js';
import {z} from 'zod';

export const ObservationOutputOptions=z.object({detail:z.enum(['semantic','full','changes']).optional(),baseObservationId:z.string().min(1).optional()});

// Model-facing MCP results do not need device-only identity and drawing fields.
// The full observation and original tree are still archived by HostSessions.
const elementFields=[
  'id','parentId','windowId','role','className','resourceId','text','textAvailable','description',
  'bounds','clickable','scrollable','editable','enabled','visible','focused',
  'checked','selected','password','placeholder','hint','errorText','paneTitle',
  'heading','stateDescription',
] as const satisfies readonly (keyof Element)[];

function semanticElement(element:Element){
  const result:Record<string,unknown>={};
  for(const field of elementFields){
    const value=element[field];
    if(value!==undefined&&(value!==''||field==='text'&&element.editable===true))result[field]=value;
  }
  return result;
}

function semanticObservation(value:any){
  if(!value||!Array.isArray(value.elements))return value;
  if(value.view==='changes')return value;
  return{...value,view:'semantic',elements:value.elements.map(semanticElement)};
}

/** A complete update of the published view, never a claim that an action worked. */
export function observationChanges(value:any,previous:any,baseObservationId?:string,semanticEvidenceAvailable=true){
  const current=semanticObservation(value),baseline=semanticObservation(previous);
  if(!current||!Array.isArray(current.elements))return value;
  const full=(reason:string)=>({...current,view:'changes',changes:{mode:'full',reason}});
  if(!baseObservationId||baseline?.id!==baseObservationId||!Array.isArray(baseline.elements))return full('baseline_missing_or_mismatched');
  if(!current.deviceId||!current.appId||!Number.isFinite(current.width)||!Number.isFinite(current.height)||['deviceId','appId','width','height','rotation','visibilityModel','treeScope'].some(key=>current[key]!==baseline[key]))return full('context_changed');
  if(!semanticEvidenceAvailable||!current.tree||!baseline.tree||current.treeError||baseline.treeError||current.treeErrorCode||baseline.treeErrorCode)return full('semantic_evidence_unavailable');
  const before=new Map<string,any>(baseline.elements.map((element:any)=>[element.id,element]));
  const after=new Map<string,any>(current.elements.map((element:any)=>[element.id,element]));
  if(before.size!==baseline.elements.length||after.size!==current.elements.length)return full('ambiguous_element_ids');
  const elements=current.elements.filter((element:any)=>JSON.stringify(element)!==JSON.stringify(before.get(element.id)));
  const removedFromViewElementIds=baseline.elements.filter((element:any)=>!after.has(element.id)).map((element:any)=>element.id);
  const elementOrder=current.elements.map((element:any)=>element.id);
  const publishedElementsChanged=elements.length>0||removedFromViewElementIds.length>0||JSON.stringify(elementOrder)!==JSON.stringify(baseline.elements.map((element:any)=>element.id));
  const delta={...current,view:'changes',elements,changes:{mode:'delta',baseObservationId,removedFromViewElementIds,elementOrder,publishedElementsChanged}};
  const whole={...current,view:'changes',changes:{mode:'full',reason:'delta_not_smaller',baseObservationId,publishedElementsChanged}};
  return Buffer.byteLength(JSON.stringify(delta))<Buffer.byteLength(JSON.stringify(whole))?delta:whole;
}

export function observationToolChanges(method:string,value:any,previous:any,baseObservationId?:string,semanticEvidenceAvailable=true){
  if(value?.observation)return{...value,observation:observationChanges(value.observation,previous,baseObservationId,semanticEvidenceAvailable)};
  if(method==='session.observe'||method==='session.act')return observationChanges(value,previous,baseObservationId,semanticEvidenceAvailable);
  return value;
}

/** Only task-scoped MCP output is projected; service/UI contracts stay intact. */
export function modelToolResult(method:string,value:any,detail?:'semantic'|'full'|'changes'){
  if(detail==='full')return value;
  if(method==='session.observe'||method==='session.act')return value?.observation?{...value,observation:semanticObservation(value.observation)}:semanticObservation(value);
  if(['session.start','session.case','session.act','session.batch','session.recover'].includes(method)&&value?.observation)
    return{...value,observation:semanticObservation(value.observation)};
  return value;
}
