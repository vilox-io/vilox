import {readFile,writeFile} from 'node:fs/promises';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {Store,id} from '../dist/store.js';import {ProjectSchema,SuiteSchema} from '../dist/contracts.js';import {parseSource} from '../dist/intake.js';import {createScenario} from '../dist/scenarios.js';
const root=process.env.MTEST_HOME;if(!root)throw new Error('MTEST_HOME required');const store=new Store(root);await store.init();const workspace=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'../..');
const inventory=JSON.parse(await readFile(path.join(workspace,'outputs/天马用例全量盘点-2026-09-24.json'),'utf8'));
const compiled=JSON.parse(await readFile(path.join(workspace,'work/full-pegasus/compiled-android.json'),'utf8'));
const original=JSON.parse(await readFile('artifacts/pegasus-ten-plan.json','utf8'));
const manifest={id:id('campaign'),createdAt:new Date().toISOString(),sourceRevision:inventory.sourceRevision,status:'prepared',cases:[]};
for(const f of inventory.files)for(const c of f.cases)manifest.cases.push({id:id('entry'),file:f.file,name:c.name,line:c.line,status:'pending',verdict:null});
for(const c of inventory.namedCrossSceneAdCases)manifest.cases.push({id:id('entry'),...c,status:'pending',verdict:null});
const project=ProjectSchema.parse({id:'bilibili-pegasus-full',name:'哔哩哔哩 · 天马全量',appId:'tv.danmaku.bili',context:'按已保存的原测试断言执行；不启动旧pytest。测试隔离不足或转换不完整则阻塞，不能删除断言。',timeoutSeconds:240,maxActions:80});await store.put('projects',project.id,project);
const plans=[];
for(const entry of manifest.cases){
 if(entry.file.includes('/iOS')){Object.assign(entry,{status:'blocked',reason:'没有提供可用 iOS 测试设备；当前 MTest iOS 执行适配未就绪',category:'device_platform'});continue;}
 if(entry.file.includes('/AndroidHd/')){Object.assign(entry,{status:'blocked',reason:'当前 Vivo 未安装 HD 测试包，未提供 HD 设备/布局条件',category:'device_platform'});continue;}
 if(/\/Android_Ui\//i.test(entry.file)){Object.assign(entry,{status:'blocked',reason:'未提供原 case 所需的已认可截图基线，不能现场生成基线再自判通过',category:'baseline'});continue;}
 if(!entry.file.endsWith('/test_feed_Android.py')){Object.assign(entry,{status:'blocked',reason:'跨场景用例尚需核对独立入口与协议/状态契约，未混算为已执行',category:'cross_scene_contract'});continue;}
 const previous=original.records.find(r=>r.name===entry.name);
 if(previous){Object.assign(entry,{status:'ready',plan:{kind:'existing',suiteId:original.suiteId,caseId:previous.caseId,sceneId:previous.sceneId,waitMs:previous.waitMs,uiReadyText:previous.uiReadyText}});continue;}
 const c=compiled.find(c=>c.name===entry.name);
 if(c?.status!=='compiled'){Object.assign(entry,{status:'blocked',reason:c?.reason??'source missing',category:'source_contract_not_translated'});continue;}
 const semanticActions=c.steps.filter(s=>s.type==='tap');const riskText=entry.name+' '+semanticActions.map(s=>JSON.stringify(s.selector)).join(' ');
 if(!process.env.MTEST_ACCOUNT_TEST_READY&&/预约|关注|点赞|投诉|下载|购买|登录/.test(riskText)){Object.assign(entry,{status:'blocked',reason:'涉及账号/下载状态，尚无专用测试账号、隔离接口与恢复条件',category:'account_isolation'});continue;}
 const source=parseSource(entry.name+'.md',Buffer.from(c.source));const sourceId=id('source');await store.put('sources',sourceId,source,true);
 const caseId=id('case');const suite=SuiteSchema.parse({id:id('suite'),title:entry.name,projectId:project.id,sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:caseId,title:entry.name,goal:'逐步执行来源中完整可翻译的检查；任何遗漏或歧义均不通过',steps:c.steps.map(s=>JSON.stringify(s)),checks:c.checks,sourceIds:['text'],constraints:[process.env.MTEST_ACCOUNT_TEST_READY?'仅操作用户已确认的专用测试账号；不做全量下载清理':'不操作账号变更，不做下载清理','计费与监测在本地回执，结果只证明客户端行为'],preconditions:[],unresolved:[]}],coverage:[{sourceId:'text',caseIds:[caseId],reason:'全部源语句经受限静态转换；未知语句整例阻塞'}]});
 await store.put('suites',suite.id,suite,true);
 const rules=[...c.rules,{id:'wise-local',host:'cm.bilibili.com',path:'/cm/api/fees/wise',method:'POST',protocol:'json',body:{code:0,message:''},required:false},{id:'mobile-local',host:'cm.bilibili.com',path:'/cm/api/conversion/mobile/v2',method:'POST',protocol:'json',body:{code:0,message:''},required:false},{id:'splash-list',host:'app.bilibili.com',path:'/x/v2/splash/list',method:'GET',protocol:'json',mode:'overlay',body:{data:{list:[]}},required:false},{id:'splash-show',host:'app.bilibili.com',path:'/x/v2/splash/show',method:'GET',protocol:'json',mode:'overlay',body:{data:{show:[]}},required:false}];
 const monitors=new Set();function walk(v){if(!v||typeof v!=='object')return;for(const [k,val] of Object.entries(v)){if(/^(show_urls?|show_1s_urls|click_urls?|play_\d+s_urls|process\d+_urls|middle_(?:click|show)_urls)$/.test(k))for(const x of Array.isArray(val)?val:[val])if(typeof x==='string')try{const u=new URL(x);if(['http:','https:'].includes(u.protocol))monitors.add(u.host+u.pathname)}catch{}walk(val)}}for(const r of c.rules)walk(r.body);
 for(const endpoint of monitors){const u=new URL('https://'+endpoint);rules.push({id:'monitor-'+rules.length,host:u.hostname,path:u.pathname,method:'GET',protocol:'json',body:{},required:false});}
 const scene=createScenario(project.id,entry.name,rules,[],[caseId]);await store.put('scenarios',scene.id,scene,true);
 Object.assign(entry,{status:'ready',plan:{kind:'compiled',suiteId:suite.id,caseId,sceneId:scene.id,steps:c.steps}});
}
await writeFile(process.env.MTEST_FULL_PLAN_PATH||'artifacts/pegasus-full-plan.json',JSON.stringify(manifest,null,2));console.log(JSON.stringify({id:manifest.id,total:manifest.cases.length,ready:manifest.cases.filter(c=>c.status==='ready').length,blocked:manifest.cases.filter(c=>c.status==='blocked').length,categories:manifest.cases.filter(c=>c.status==='blocked').reduce((a,c)=>(a[c.category]=(a[c.category]??0)+1,a),{})}));
