import {z} from 'zod';
import type {Store} from './store.js';

const collections={
  projects:{kind:'projects',fields:{name:'name',appId:'appId',platform:'platform',profileId:'profileId',deviceId:'deviceId',updatedAt:'updatedAt'}},
  requests:{kind:'test-requests',fields:{projectId:'projectId',title:'title',createdAt:'createdAt'}},
  plans:{kind:'test-plans',fields:{projectId:'projectId',requestId:'requestId',title:'title',appId:'project.appId',platform:'project.platform',profileId:'project.profileId',sourceHash:'sourceHash',createdAt:'createdAt'}},
  scenarios:{kind:'scenarios',fields:{projectId:'projectId',name:'name',createdAt:'createdAt'}},
  explorations:{kind:'explorations',fields:{projectId:'projectId',status:'status',appId:'project.appId',platform:'project.platform',deviceId:'device.id',cleanupStatus:'cleanup.status',startedAt:'startedAt',endedAt:'endedAt'}},
  attempts:{kind:'run-attempts',fields:{specId:'specId',projectId:'projectId',planId:'planId',deviceId:'device.id',platform:'device.platform',status:'status',verdict:'verdict',evidenceBundleId:'evidenceBundleId',cleanupStatus:'cleanup.status',startedAt:'startedAt',endedAt:'endedAt'}},
  reports:{kind:'test-reports',fields:{attemptId:'attemptId',projectId:'projectId',planId:'planId',verdict:'verdict',evidenceBundleId:'evidenceBundleId',total:'summary.total',passed:'summary.passed',failed:'summary.failed',blocked:'summary.blocked',inconclusive:'summary.inconclusive',createdAt:'createdAt'}},
  recordings:{kind:'inspector-recordings',fields:{title:'title',appId:'appId',platform:'platform',recordedSteps:'recordedSteps',closed:'closed',createdAt:'createdAt',updatedAt:'updatedAt'}},
  suites:{kind:'suite-results',fields:{status:'status',config:'config',startedAt:'startedAt',finishedAt:'finishedAt',reportStatus:'report.status'}},
  batches:{kind:'batch-results',fields:{status:'status',verdict:'verdict',startedAt:'startedAt',finishedAt:'finishedAt',cleanupStatus:'cleanup.status'}},
} as const;
export const WorkspaceCollectionSchema=z.enum(['projects','requests','plans','scenarios','explorations','attempts','reports','recordings','suites','batches']);
export const WorkspaceReadInputSchema=z.object({
  collection:WorkspaceCollectionSchema.optional(),
  id:z.string().regex(/^[a-zA-Z0-9_.-]+$/).optional(),
  cursor:z.string().min(1).max(2048).optional(),
  limit:z.number().int().min(1).max(100).default(20),
}).strict().superRefine((input,context)=>{
  if((input.id||input.cursor)&&!input.collection)context.addIssue({code:'custom',message:'A record ID or cursor requires its collection'});
  if(input.id&&input.cursor)context.addIssue({code:'custom',message:'Record detail and history pagination cannot be combined'});
});
export const WorkspaceRecordInputSchema=z.object({collection:WorkspaceCollectionSchema,id:z.string().regex(/^[a-zA-Z0-9_.-]+$/)}).strict();

export function workspaceReadRequest(input:unknown){
  const value=WorkspaceReadInputSchema.parse(input);
  return value.id?{method:'workspace.record',input:{collection:value.collection!,id:value.id}}:{method:'workspace.overview',input:{collection:value.collection,cursor:value.cursor,limit:value.limit}};
}
export function workspaceRecordKind(collection:z.infer<typeof WorkspaceCollectionSchema>){return collections[collection].kind;}

export async function workspaceSummary(store:Store,input:unknown){
  const value=WorkspaceReadInputSchema.parse(input);
  if(value.id)throw Error('Use workspace.record for full record detail');
  const selected=value.collection?[value.collection]:WorkspaceCollectionSchema.options;
  const pages=await Promise.all(selected.map(async name=>{
    const descriptor=collections[name];
    return{name,page:await store.summaryPage(descriptor.kind,descriptor.fields,{limit:value.limit,cursor:value.cursor})};
  }));
  return{
    history:{mode:'summary',consistency:'live',limit:value.limit,counts:Object.fromEntries(pages.map(({name,page})=>[name,page.total])),pages:Object.fromEntries(pages.map(({name,page})=>[name,{returned:page.items.length,total:page.total,...(page.nextCursor?{nextCursor:page.nextCursor}:{})}]))},
    ...Object.fromEntries(pages.map(({name,page})=>[name,page.items])),
  };
}
