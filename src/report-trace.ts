import type {EvidenceBundle,RunAttempt,RunSpec,RunEvent,TestReport} from '@vela/wright';
import type {Store} from './store.js';
import {readdir} from 'node:fs/promises';

export function assembleTrace(report:TestReport,attempt:RunAttempt,evidence:EvidenceBundle,events:RunEvent[]){
 if(report.attemptId!==attempt.id||evidence.attemptId!==attempt.id||report.evidenceBundleId!==evidence.id)throw new Error('Report evidence ownership differs');
 const owned=new Set(evidence.artifacts),observations=new Map<string,{eventId:string;screenshot?:string;tree?:string}>();
 const artifact=(value:unknown)=>typeof value==='string'&&owned.has(value)?value:undefined;
 for(const event of events){const data=event.data as any;if(event.type==='observation'&&typeof data?.id==='string')observations.set(data.id,{eventId:event.id,screenshot:artifact(data.artifacts?.screenshot),tree:artifact(data.artifacts?.tree)});}
 const rows=events.map(event=>{
  const data=event.data as any,observationId=event.type==='observation'?data?.id:data?.action?.observationId??data?.observationId;
  const category=event.type==='observation'?'observation':/diagnostic/.test(event.type)?'diagnostic':/check|assert|screenshot_comparison/.test(event.type)?'assertion':/model|agent_plan/.test(event.type)?'model':/network|traffic|fixture/.test(event.type)?'protocol':/cleanup|closed|release/.test(event.type)?'cleanup':/attachment/.test(event.type)?'attachment':/action|step|operation|target_revalidation/.test(event.type)?'action':'lifecycle';
  const referenced=typeof observationId==='string'?observations.get(observationId):undefined;
  return{...event,category,observationId,...referenced,attachment:artifact(data?.path),...(event.type==='screenshot_comparison'?{baseline:artifact(data?.baseline),diff:artifact(data?.diff)}:{})};
 });
 const eventIds=new Set(events.map(event=>event.id));
 const checks=report.caseResults.flatMap(result=>result.checks.map(check=>({...check,caseId:result.caseId,evidence:check.evidenceIds.map(id=>({id,...(eventIds.has(id)?{eventId:id}:{}),...observations.get(id),network:evidence.networkFlowIds.includes(id)}))})));
 return{report,attempt,evidence,rows,checks,networkFlowIds:evidence.networkFlowIds,artifacts:evidence.artifacts};
}
export async function reportTrace(store:Store,id:string){
 const report=await store.get<TestReport>('test-reports',id);
 const [attempt,evidence,events,plan]=await Promise.all([store.get<RunAttempt>('run-attempts',report.attemptId),store.get<EvidenceBundle>('evidence-bundles',report.evidenceBundleId),store.events(report.attemptId),store.get('test-plans',report.planId)]);
 const spec=await store.get<RunSpec>('run-specs',attempt.specId);
 if(spec.id!==attempt.specId||spec.planId!==report.planId||spec.projectId!==report.projectId)throw new Error('Report execution configuration ownership differs');
 const trace=assembleTrace(report,attempt,evidence,events),networkNames=new Set(evidence.networkFlowIds.map(networkId=>`flow_${networkId}.json`));
 try{for(const name of await readdir(store.file('artifacts',attempt.id,'network')))if(/^intercept_[a-f0-9]{24}\.json$/.test(name))networkNames.add(name);}catch(error:any){if(error.code!=='ENOENT')throw error;}
 const networkArtifacts:string[]=[];for(const name of networkNames){const relative=`artifacts/${attempt.id}/network/${name}`;try{await store.ownedArtifact(relative);networkArtifacts.push(relative);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
 return{...trace,artifacts:[...new Set([...trace.artifacts,...networkArtifacts])],plan,spec};
}
