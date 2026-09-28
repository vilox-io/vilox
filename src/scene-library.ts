import {z} from 'zod';
import {Store,digest,id} from './store.js';
import {ScenarioSchema,SuiteSchema,type Project,type Scenario,type Suite} from './contracts.js';
import {validateScenario,createScenario} from './scenarios.js';
import {requireBilibili} from './bilibili-workspace.js';
export const SceneAssetSchema=z.object({
 schema:z.literal('mtest-scene-v1'),id:z.string(),familyId:z.string(),previousId:z.string().optional(),name:z.string().min(1),projectId:z.string(),platform:z.enum(['android','ios','harmony']),appId:z.string(),placementId:z.string().optional(),tags:z.array(z.string()),description:z.string(),
 scenarioIds:z.array(z.string()).min(1),suiteId:z.string().optional(),sourceId:z.string().optional(),source:z.object({kind:z.enum(['manual','catalog','legacy','generated']),reference:z.string(),hash:z.string().optional()}),createdAt:z.string(),hash:z.string(),
});
export type SceneAsset=z.infer<typeof SceneAssetSchema>;
const content=(a:SceneAsset)=>{const {id,hash,createdAt,...data}=a;return data};
export async function sceneAsset(store:Store,key:string){const a=SceneAssetSchema.parse(await store.get('scene-assets',key));if(digest(content(a))!==a.hash)throw Error('场景资产校验失败');return a}
export async function saveSceneAsset(store:Store,input:any){
 const v=z.object({projectId:z.string(),name:z.string().trim().min(1),description:z.string().default(''),placementId:z.string().optional(),tags:z.array(z.string()).default([]),scenarioIds:z.array(z.string()).min(1),suiteId:z.string().optional(),sourceId:z.string().optional(),previousId:z.string().optional(),source:z.object({kind:z.enum(['manual','catalog','legacy','generated']),reference:z.string(),hash:z.string().optional()}).default({kind:'manual',reference:'local'})}).strict().parse(input);
 const p=requireBilibili(await store.get<Project>('projects',v.projectId));const prior=v.previousId?await sceneAsset(store,v.previousId):undefined;
 if(prior&&prior.projectId!==p.id)throw Error('不能跨工作环境覆盖场景');
 if(new Set(v.scenarioIds).size!==v.scenarioIds.length)throw Error('场景版本引用重复');
 const scenes=await Promise.all(v.scenarioIds.map(k=>store.get<Scenario>('scenarios',k)));
 for(const s of scenes){validateScenario(s);if(s.projectId!==p.id)throw Error('Mock 数据属于其他工作环境')}
 if(Boolean(v.suiteId)!==Boolean(v.sourceId))throw Error('固定用例与需求来源必须同时绑定');
 if(v.suiteId){const suite=SuiteSchema.parse(await store.get('suites',v.suiteId!));const source=await store.get<any>('sources',v.sourceId!);if(suite.projectId!==p.id||suite.sourceHash!==source.hash)throw Error('用例或需求版本不一致');if(scenes.some(s=>s.caseIds.some(k=>!suite.cases.some(c=>c.id===k))))throw Error('Mock 引用了套件以外的用例')}
 const a=SceneAssetSchema.parse({...v,schema:'mtest-scene-v1',id:id('asset'),familyId:prior?.familyId??id('family'),platform:p.platform,appId:p.appId,createdAt:new Date().toISOString(),hash:''});a.hash=digest(content(a));await store.put('scene-assets',a.id,a,true);return a;
}
export async function libraryBundle(store:Store,ids:string[]){
 if(!ids.length||new Set(ids).size!==ids.length)throw Error('请选择不重复的场景版本');
 const assets=await Promise.all(ids.map(k=>sceneAsset(store,k)));
 const scenarioIds=[...new Set(assets.flatMap(a=>a.scenarioIds))];
 const scenarios=await Promise.all(scenarioIds.map(k=>store.get<Scenario>('scenarios',k)));
 const suiteIds=[...new Set(assets.flatMap(a=>a.suiteId?[a.suiteId]:[]))];const suites=await Promise.all(suiteIds.map(k=>store.get<Suite>('suites',k)));
 const sources=await Promise.all([...new Set(assets.flatMap(a=>a.sourceId?[a.sourceId]:[]))].map(async key=>({id:key,value:await store.get('sources',key)})));
 const data={format:'mtest-team-bundle-v1' as const,assets,scenarios,suites,sources};return{...data,hash:digest(data)};
}
export async function importLibraryBundle(store:Store,projectId:string,input:any){
 const p=requireBilibili(await store.get<Project>('projects',projectId));
 const b=z.object({format:z.literal('mtest-team-bundle-v1'),assets:z.array(SceneAssetSchema).min(1).max(500),scenarios:z.array(ScenarioSchema).max(1000),suites:z.array(SuiteSchema).max(500),sources:z.array(z.object({id:z.string(),value:z.unknown()})).max(500),hash:z.string()}).strict().parse(input);
 const {hash,...data}=b;if(digest(data)!==hash)throw Error('团队包哈希不一致');
 const available=new Map(b.scenarios.map(s=>[s.id,s]));if(available.size!==b.scenarios.length||new Set(b.assets.map(a=>a.id)).size!==b.assets.length)throw Error('团队包有重复身份');
 for(const s of b.scenarios)validateScenario(s);
 for(const a of b.assets){if(digest(content(a))!==a.hash)throw Error('资产哈希不一致');if(a.platform!==p.platform||a.appId!==p.appId)throw Error('团队场景客户端不匹配');if(a.scenarioIds.some(k=>!available.has(k)||available.get(k)!.projectId!==a.projectId))throw Error('场景数据引用缺失或越界');if(a.suiteId){const suite=b.suites.find(s=>s.id===a.suiteId),source=b.sources.find(s=>s.id===a.sourceId);if(!suite||!source||suite.projectId!==a.projectId||suite.sourceHash!==(source.value as any)?.hash)throw Error('固定用例或来源缺失');if(a.scenarioIds.some(k=>available.get(k)!.caseIds.some(key=>!suite.cases.some(c=>c.id===key))))throw Error('场景引用了用例范围以外的数据')}}
 // Validate before writes. Remap only local artifact identities, preserving source provenance.
 const scenarioMap=new Map<string,string>(),suiteMap=new Map<string,string>(),sourceMap=new Map<string,string>();
 for(const source of b.sources){const key=id('source');await store.put('sources',key,source.value,true);sourceMap.set(source.id,key)}
 for(const suite of b.suites){const key=id('suite');await store.put('suites',key,{...suite,id:key,projectId},true);suiteMap.set(suite.id,key)}
 for(const s of b.scenarios){const next=createScenario(projectId,s.name,s.rules,[],s.caseIds);next.notes=s.notes;await store.put('scenarios',next.id,next,true);scenarioMap.set(s.id,next.id)}
 const imported=[];
 for(const a of b.assets)imported.push(await saveSceneAsset(store,{projectId,name:a.name,description:a.description,placementId:a.placementId,tags:a.tags,scenarioIds:a.scenarioIds.map(k=>scenarioMap.get(k)!),suiteId:a.suiteId?suiteMap.get(a.suiteId):undefined,sourceId:a.sourceId?sourceMap.get(a.sourceId):undefined,source:{kind:a.source.kind,reference:'team:'+a.id,hash:a.hash}}));
 return{imported,bundleHash:hash};
}
