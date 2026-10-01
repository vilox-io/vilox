import { Store } from './store.js';
import type {RunRecord} from './contracts.js';
import {trafficReport} from './traffic.js';

// The UI still reads full events; the agent receives bounded evidence references.
export async function compactReport(store:Store,runId:string){
 const run=await store.get<RunRecord>('runs',runId),events=await store.events(runId);
 return{run,totalEvents:events.length,observations:events.filter(e=>e.type==='observation').map(e=>{const d=e.data as any;return{eventId:e.id,at:e.at,id:d.id,appId:d.appId,screenshot:d.screenshot,tree:d.tree,treeError:d.treeError,treeSource:d.treeSource,timings:d.timings,warnings:d.warnings}}),events:events.filter(e=>e.type!=='observation'&&e.type!=='run_finished').map(e=>['check','batch_started','batch_completed','batch_paused','action_intent','action','action_rejected','action_error','app_launch_requested','app_launched','proxy_attached','proxy_restored','capture_finished','capture_error','capture_warning','failure_context','video_coverage','cleanup_error'].includes(e.type)?e:{id:e.id,at:e.at,type:e.type,detail:'Saved in full run events'})};
}
export async function trafficPage(store:Store,runId:string,offset:number,limit:number){
 const report=await trafficReport(store,runId);
 return{total:report.total,totalEndpoints:report.endpoints.length,totalInterceptionFailureGroups:report.interceptionFailures.length,scope:report.scope,offset,nextOffset:offset+limit<Math.max(report.endpoints.length,report.interceptionFailures.length)?offset+limit:null,endpoints:report.endpoints.slice(offset,offset+limit),interceptionFailures:report.interceptionFailures.slice(offset,offset+limit),counts:{incomplete:report.requests.filter(r=>r.complete===false).length,decodeErrors:report.requests.filter(r=>r.decodeError).length,tlsHandshakeFailures:report.interceptionFailures.reduce((count,f)=>count+f.count,0)}};
}
export async function adExposurePage(store:Store,runId:string,offset:number,limit:number){
 const report=await trafficReport(store,runId);
 return{total:report.adExposureLinks.length,offset,nextOffset:offset+limit<report.adExposureLinks.length?offset+limit:null,links:report.adExposureLinks.slice(offset,offset+limit),scope:'Read-only identity links from a complete View response to captured wise uploads. A case expectation and complete capture window are still required for a verdict.'};
}
export async function feedAdExposurePage(store:Store,runId:string,offset:number,limit:number){
 const report=await trafficReport(store,runId);
 return{total:report.feedAdExposureLinks.length,offset,nextOffset:offset+limit<report.feedAdExposureLinks.length?offset+limit:null,links:report.feedAdExposureLinks.slice(offset,offset+limit),scope:'Read-only identity links from injected Tianma feed cards to captured wise uploads. Frozen case expectations and a complete capture window determine the verdict.'};
}
