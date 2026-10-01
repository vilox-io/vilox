import {z} from 'zod';
import {ProjectSchema,type Project} from './contracts.js';
import {Store} from './store.js';
export const bilibiliTargets=[
 {id:'android',name:'哔哩哔哩 Android',platform:'android',appId:'tv.danmaku.bili'},
 {id:'android-hd',name:'哔哩哔哩 Android HD',platform:'android',appId:'tv.danmaku.bilibilihd'},
 {id:'ios',name:'哔哩哔哩 iOS',platform:'ios',appId:'com.bilibili.bilianime'},
 {id:'harmony',name:'哔哩哔哩鸿蒙',platform:'harmony',appId:'yylx.danmaku.bili'},
] as const;
export function bilibiliTarget(project:Pick<Project,'platform'|'appId'>){return bilibiliTargets.find(t=>t.platform===project.platform&&t.appId===project.appId)}
export function requireBilibili(project:Project){if(!bilibiliTarget(project))throw Error('当前工作空间只支持哔哩哔哩已登记的客户端');return project}
export async function ensureBilibiliWorkspace(store:Store){
 const projects=(await store.list<Project>('projects')).filter(bilibiliTarget);
 if(!projects.length){const p=ProjectSchema.parse({id:'bilibili-android',name:'哔哩哔哩 Android',appId:'tv.danmaku.bili',platform:'android',contextProvider:'kntr-oops'});await store.put('projects',p.id,p,true);projects.push(p)}
 return {name:'哔哩哔哩广告验证',targets:bilibiliTargets,projects};
}
export async function configureBilibili(store:Store,input:unknown){
 const v=z.object({targetId:z.enum(['android','android-hd','ios','harmony']),projectId:z.string().optional(),repositoryPath:z.string().optional(),fixtureRoots:z.array(z.string()).max(8).optional(),schemaPath:z.string().optional(),context:z.string().optional()}).strict().parse(input);
 const target=bilibiliTargets.find(t=>t.id===v.targetId)!;
 const existing=v.projectId?requireBilibili(await store.get<Project>('projects',v.projectId)):undefined;
 if(existing&&(existing.appId!==target.appId||existing.platform!==target.platform))throw Error('不能改变已有运行的客户端身份，请添加对应平台环境');
 if(!existing&&(await store.list<Project>('projects')).some(project=>project.platform===target.platform&&project.appId===target.appId))throw Error('该哔哩哔哩客户端环境已存在，请选择现有环境编辑');
 const project=ProjectSchema.parse({...existing,id:existing?.id??'bilibili-'+target.id,name:target.name,appId:target.appId,platform:target.platform,contextProvider:'kntr-oops',...(v.repositoryPath!==undefined?{repositoryPath:v.repositoryPath}:{}),...(v.fixtureRoots?{fixtureRoots:v.fixtureRoots}:{}),...(v.schemaPath?{schemaPath:v.schemaPath,...(v.schemaPath!==existing?.schemaPath?{schemaSnapshot:undefined}:{})}:{}),...(v.context!==undefined?{context:v.context}:{})});
 await store.put('projects',project.id,project);return project;
}
