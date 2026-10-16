import {digest} from './identity.js';
import type {Project} from './contracts.js';
import type {ModelObservation} from './observation.js';

export interface ModelUsage {usageStatus?:'known'|'estimated'|'unavailable';usageComplete?:boolean;inputTokens?:number;outputTokens?:number;cacheReadTokens?:number;cacheWriteTokens?:number;reservedTokens?:number;reservedCostUsd?:number;unsettledReservation?:{tokens?:number;costUpperBoundUsd?:number};budget?:{accountedTokens?:number;reservedTokens?:number;accountedCostUpperBoundUsd?:number;reservedCostUpperBoundUsd?:number;unmeteredCalls:number}}
export interface ModelHistoryEntry {action:unknown;outcome:'completed'|'rejected';error?:string;result?:unknown}
export interface ContextLedgerEntry {index:number;reference:string;action:unknown;outcome:'completed'|'rejected';resultReference?:string}
/** Retain the full audit elsewhere. Compaction never invents success or forgets completed side effects. */
export function boundedModelContext(project:Project,observation:ModelObservation,history:readonly ModelHistoryEntry[]){
  const explicit=project.modelBudget?.maxInputTokens;
  const maxCharacters=Math.min(100000,explicit===undefined?100000:Math.max(512,explicit*2));
  const ledger:ContextLedgerEntry[]=history.map((entry,index)=>({index,reference:digest(entry),action:entry.action,outcome:entry.outcome,...(entry.result===undefined?{}:{resultReference:digest(entry.result)})}));
  const recent=history.slice(-8).map(entry=>({...entry,...(entry.error===undefined?{}:{error:entry.error.slice(0,1000)}),...(entry.result===undefined?{}:{result:JSON.stringify(entry.result).length<=2000?entry.result:{evidenceReference:digest(entry.result),omitted:true}})}));
  const projected=structuredClone(observation);
  const overhead=JSON.stringify({ledger,history:recent,observation:{...projected,elements:[],screenshot:undefined,...(projected.screenText?{screenText:{...projected.screenText,lines:[]}}:{})}}).length;
  let used=overhead;const retained=[];
  for(const element of projected.elements){const size=JSON.stringify(element).length;if(used+size>maxCharacters)break;retained.push(element);used+=size;}
  const omitted=projected.elements.length-retained.length;projected.elements=retained;projected.omittedElements+=omitted;if(omitted)projected.treeComplete=false;
  let omittedText=0;
  if(projected.screenText){const lines=[];for(const line of projected.screenText.lines){const size=JSON.stringify(line).length;if(used+size>maxCharacters)break;lines.push(line);used+=size;}omittedText=projected.screenText.lines.length-lines.length;projected.screenText.lines=lines;projected.screenText.omittedLines+=omittedText;projected.screenText.truncated=projected.screenText.truncated||omittedText>0;}
  if(overhead>maxCharacters)throw new Error('Model context budget cannot retain the completed-action ledger; no request dispatched');
  return{observation:projected,history:recent,context:{ledger,historyCount:history.length,compacted:history.length>recent.length||omitted>0||omittedText>0,measurement:'character-bound-projection' as const,characters:used}};
}
export function summarizeModelUsage(calls:number,events:readonly Record<string,unknown>[]){
  const finite=(value:unknown):value is number=>typeof value==='number'&&Number.isFinite(value)&&value>=0;
  const accounted=events.filter(event=>event.usageStatus!=='unavailable'&&finite(event.inputTokens)&&finite(event.outputTokens));
  const measured=events.filter(event=>event.usageStatus!=='estimated');
  const anyMeasurement=events.some(event=>finite(event.inputTokens)||finite(event.outputTokens));
  const known=accounted.filter(event=>event.usageStatus!=='estimated'),estimated=accounted.length-known.length,missing=Math.max(0,calls-accounted.length);
  const complete=missing===0&&accounted.every(event=>event.usageComplete!==false);
  const unsettled=events.filter(event=>event.usageComplete===false||event.usageStatus==='unavailable'||!finite(event.inputTokens)||!finite(event.outputTokens));
  const reservations=unsettled.map(event=>event.unsettledReservation as ModelUsage['unsettledReservation']);
  const reservationTotal=(field:'tokens'|'costUpperBoundUsd')=>calls>events.length||reservations.some(reservation=>!finite(reservation?.[field]))?undefined:reservations.reduce((sum,reservation)=>sum+reservation![field]!,0);
  return{calls,usageStatus:calls===0||complete&&estimated===0?'known' as const:complete?'estimated' as const:anyMeasurement?'partial' as const:'unavailable' as const,measuredCalls:known.length,estimatedCalls:estimated,unavailableCalls:missing,
    ...(complete?{inputTokens:accounted.reduce((sum,e)=>sum+Number(e.inputTokens),0),outputTokens:accounted.reduce((sum,e)=>sum+Number(e.outputTokens),0)}:{}),
    measuredInputTokens:measured.reduce((sum,e)=>sum+(finite(e.inputTokens)?e.inputTokens:0),0),measuredOutputTokens:measured.reduce((sum,e)=>sum+(finite(e.outputTokens)?e.outputTokens:0),0),
    estimatedInputTokens:accounted.filter(e=>e.usageStatus==='estimated').reduce((sum,e)=>sum+Number(e.inputTokens),0),estimatedOutputTokens:accounted.filter(e=>e.usageStatus==='estimated').reduce((sum,e)=>sum+Number(e.outputTokens),0),
    reservedTokens:reservationTotal('tokens'),reservedCostUsd:reservationTotal('costUpperBoundUsd'),
    durationMs:events.reduce((sum,e)=>sum+(finite(e.durationMs)?e.durationMs:0),0)};
}
