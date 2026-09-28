import {z} from 'zod';import {Store,digest,id} from './store.js';
const locks=new Map<string,Promise<unknown>>();
const identity=z.string().regex(/^[A-Za-z0-9_-]+$/);
function keyFor(projectId:string,kind:string,ownerId?:string,documentId?:string){identity.parse(projectId);z.enum(['goal','mock']).parse(kind);if(ownerId)identity.parse(ownerId);if(documentId)identity.parse(documentId);if(documentId&&!ownerId)throw Error('文档草稿必须归属一项工作');return [projectId,kind,ownerId,documentId].filter(Boolean).join('.')}
export async function readDraft(store:Store,projectId:string,kind:string,ownerId?:string,documentId?:string){
 if(ownerId&&!documentId){try{const head=await store.get<any>('draft-heads',keyFor(projectId,kind,ownerId));documentId=head.documentId;}catch(e:any){if(e.code!=='ENOENT')throw e;}}
 const key=keyFor(projectId,kind,ownerId,documentId);try{return await store.get<any>('drafts',key)}catch(e:any){if(e.code!=='ENOENT')throw e;return{projectId,kind,ownerId,documentId,revision:0,payload:null}}
}
export async function saveDraft(store:Store,input:any){
 const v=z.object({projectId:identity,kind:z.enum(['goal','mock']),ownerId:identity.optional(),documentId:identity.optional(),revision:z.number().int().min(0),payload:z.unknown()}).strict().parse(input);await store.get('projects',v.projectId);if(JSON.stringify(v.payload).length>8*1024*1024)throw Error('草稿超过8 MB');
 if(v.ownerId){const owner=await store.get<any>('test-works',v.ownerId);if(owner.projectId!==v.projectId)throw Error('草稿不属于当前工作');}
 const key=keyFor(v.projectId,v.kind,v.ownerId,v.documentId),lockKey=store.root+'/'+key,previous=locks.get(lockKey)??Promise.resolve();
 const operation=previous.catch(()=>{}).then(async()=>{
  // A specific document uses its own revision; the last-open pointer never changes that identity.
  let old:any;try{old=await store.get('drafts',key)}catch(e:any){if(e.code!=='ENOENT')throw e;old={revision:0,payload:null}}
  if(old.revision!==v.revision){const copy=id('draft_conflict');await store.put('draft-conflicts',copy,{...v,id:copy,sharedRevision:old.revision,at:new Date().toISOString()},true);throw Error('另一个窗口已修改此草稿；你的输入已独立保留：'+copy);}
  if(digest(old.payload)===digest(v.payload))return old;
  const result={...v,revision:v.revision+1,updatedAt:new Date().toISOString()};await store.put('drafts',key,result);
  if(v.ownerId&&v.documentId)await store.put('draft-heads',keyFor(v.projectId,v.kind,v.ownerId),{documentId:v.documentId});return result;
 });locks.set(lockKey,operation);try{return await operation}finally{if(locks.get(lockKey)===operation)locks.delete(lockKey)}
}
