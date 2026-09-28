import {z} from 'zod';
import {Store,bytesHash,id} from './store.js';
import {parseExactJSON} from './exact-json.js';
import {requireBilibili} from './bilibili-workspace.js';
import type {Project} from './contracts.js';
import {getField} from './scenarios.js';
import {stringifyExactJSON} from './exact-json.js';
export async function importSample(store:Store,input:any){
 const v=z.object({projectId:z.string(),name:z.string().min(1),text:z.string(),source:z.string().default('local-file')}).strict().parse(input);const project=requireBilibili(await store.get<Project>('projects',v.projectId));
 if(Buffer.byteLength(v.text)>16*1024*1024)throw Error('单个样本超过16 MB');const body=parseExactJSON(v.text,false);if(!body||typeof body!=='object')throw Error('样本需要 JSON 对象或数组');
 const hash=bytesHash(Buffer.from(v.text));const previous=(await listSamples(store,v.projectId)).find(s=>s.projectId===v.projectId&&s.hash===hash&&s.name===v.name);if(previous)return summary(previous);
 const labels=v.name.replace(/\.(json|png|jpe?g)$/i,'').split('+');const card=/^card_type(\d+)$/.exec(labels[0]??'')?.[1];const declaredPlatform=labels[1];
 const sample={id:id('sample'),projectId:project.id,name:v.name,hash,source:v.source,body,createdAt:new Date().toISOString(),cardType:card?Number(card):undefined,declaredPlatform:['Android','iOS','harmony'].includes(declaredPlatform??'')?declaredPlatform:undefined,tags:labels.length>2?labels.slice(2,-1):[],status:'unverified',note:'Filename labels are source hints, not accepted expectations or platform compatibility.'};await store.put('samples',sample.id,sample,true);await store.put('sample-index',sample.id,summary(sample));return summary(sample);
}
export function summary(sample:any){const {body,...meta}=sample;return{...meta,bodyKeys:body&&typeof body==='object'?Object.keys(body):[]}}
export function sampleExcerpt(sample:any,field='',offset=0,limit=10){
 const found=getField(sample.body,field);if(!found.exists)throw Error('样本中没有这个字段');const value=found.value;
 const selected=Array.isArray(value)?value.slice(offset,offset+limit):value;
 const truncated=stringifyExactJSON(selected).length>60000;
 return{...summary(sample),field,total:Array.isArray(value)?value.length:undefined,nextOffset:Array.isArray(value)&&offset+limit<value.length?offset+limit:null,truncated,body:truncated?undefined:selected,keys:value&&typeof value==='object'&&!Array.isArray(value)?Object.keys(value):undefined,note:truncated?'内容较大，请按字段路径继续读取；完整输入仍会由场景生成器保存。':'所选输入，不是验收预期。'};
}

export async function prepareFeedSample(store:Store,input:any){
 const v=z.object({sampleId:z.string(),surface:z.enum(['home_feed','story']),name:z.string().trim().min(1)}).strict().parse(input);
 const sample=await store.get<any>('samples',v.sampleId);const project=requireBilibili(await store.get<Project>('projects',sample.projectId));
 if(project.platform!=='android')throw Error('此数据适配尚未完成其他平台验收');
 const body=sample.body;if(body?.code!==0||!body.data||!Array.isArray(body.data.items)||!body.data.config)throw Error('需要完整的 feed 响应外壳、items 和 config；局部广告片段应先与接口响应配对');
 const {RuleSchema}=await import('./contracts.js');const {createScenario}=await import('./scenarios.js');
 const scene=createScenario(project.id,v.name,[RuleSchema.parse({id:id('rule'),host:'app.bilibili.com',path:v.surface==='home_feed'?'/x/v2/feed/index':'/x/v2/feed/index/story',method:'GET',protocol:'json',mode:'replace',body,status:200})]);
 scene.notes=JSON.stringify({source:'provided-feed-sample',sampleId:sample.id,sampleHash:sample.hash,scope:'Full local response; all GET requests at selected path within the chosen device session. Not an accepted business result.'});await store.put('scenarios',scene.id,scene,true);return scene;
}

export async function listSamples(store:Store,projectId:string){
 const index=await store.list<any>('sample-index'),seen=new Set(index.map(s=>s.id));
 for(const key of await store.keys('samples'))if(!seen.has(key)){const sample=summary(await store.get('samples',key));await store.put('sample-index',key,sample);index.push(sample)}
 return index.filter(s=>s.projectId===projectId);
}
