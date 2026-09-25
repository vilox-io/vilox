// Extract selected case semantics and clone fixtures; never import or execute legacy pytest.
import {readFile,writeFile,mkdir} from 'node:fs/promises';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {Store,id,bytesHash} from '../dist/store.js';import {ProjectSchema,SuiteSchema} from '../dist/contracts.js';import {parseSource} from '../dist/intake.js';import {createScenario} from '../dist/scenarios.js';
const root=process.env.MTEST_HOME;if(!root)throw new Error('Set MTEST_HOME');const store=new Store(root);await store.init();
const legacy=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'../../work/gradation-air-audit');
const project=ProjectSchema.parse({id:'bilibili-pegasus-ten',name:'哔哩哔哩 · 天马10例',appId:'tv.danmaku.bili',context:'从 gradation_air ca0208e 的十条 Android 天马 case 提取。保留原业务断言，独立 Mock 和本地计费回执。仅客户端验证；旧 fixture 与当前包兼容性须运行确认。',timeoutSeconds:180,maxActions:30});await store.put('projects',project.id,project);
const sourceCode=await readFile(path.join(legacy,'tests/ad/Android/test_feed_Android.py'),'utf8');
const selection=[
 ['cold3','test_3卡冷启曝光','feed_3dinline.json',9000,'ad',0,3],
 ['cold27','test_27卡冷启曝光','feed_3dinline.json',9000,'ad',0,27],
 ['feedcold','test_天马卡片冷启曝光','feed_3dinline.json',9000,'ad',0,'3'],
 ['inventory','test_天马卡片库存曝光','feed_with_ad_loc.json',6000,'inventory',4],
 ['bannerfirst','test_banner首帧曝光','first_focus_lottie.json',6000,'bannerfirst',0],
 ['bannersecond','test_banner第二帧曝光','feed_adinline_with_imax.json',6000,'bannersecond',0],
 ['bannerloc1','test_banner第一帧库存曝光','feed_adinline_with_imax.json',6000,'bannerloc1',0],
 ['bannerloc2','test_banner第二帧库存曝光','feed_adinline_with_imax.json',5000,'bannerloc2',0],
 ['mark1','test_广告标1','feed_cmSingleV1.json',3000,'mark',1],
 ['mark3','test_广告标3','feed_with_ad.json',3000,'mark',0],
];
const cases=[],scenes=[],records=[],sourceParts=[];
function fields(ad,banner=false,loc=false){
 const out=loc?{src_id:ad.src_id,resource_id:ad.resource_id,network:'wifi',is_ad:0,server_type:ad.server_type}:{src_id:ad[banner?'src_id':'source'],resource_id:ad[banner?'resource_id':'resource'],ip:ad.client_ip,network:'wifi',is_ad:Object.hasOwn(ad,'extra')?'1':'0'};
 if(!loc)for(const [key,target,def] of [['index','idx','0'],['card_index','card_index','-1'],['server_type','server_type','-1']]){if(!Object.hasOwn(ad,key))out[target]=def;else if(ad[key]!==null)out[target]=ad[key];}
 if(Object.values(out).some(v=>v===undefined))throw new Error('Fixture lacks source-required report field');
 return Object.fromEntries(Object.entries(out).map(([k,v])=>['/'+k,v]));
}
for(const [key,name,file,waitMs,kind,index,cardType] of selection){
 const bytes=await readFile(path.join(legacy,'data/ad',file)),body=JSON.parse(bytes.toString());const marker=id('test_'+key);const items=body.data.items;
 let ad,expectedFields,filters,events=['show'];
 if(kind==='ad'){
  ad=items[index].ad_info;ad.ad_cb=marker;ad.extra.card.title='广告mock自动化卡片';ad.extra.card.card_type=cardType;items[index].request_id='business_card-'+marker;filters={'/ad_cb':marker};expectedFields=fields(ad);events=['show','strict_show'];
 }else if(kind==='inventory'){
  ad=items[index].ad_info;ad.request_id=marker;filters={'/request_id':marker};expectedFields=fields(ad);
 }else if(kind==='bannerfirst'||kind==='bannersecond'){
  if(kind==='bannersecond'){items[1].card_type='';items[0].banner_item[0].ad_banner='';}
  ad=items[0].banner_item[kind==='bannerfirst'?0:2].ad_banner;ad.ad_cb=marker;ad.extra.card.title='mock-title';ad.request_id='business_card-'+marker;filters={'/ad_cb':marker};expectedFields=fields(ad,true);if(kind==='bannerfirst')events=['show','video_play'];
 }else if(kind.startsWith('bannerloc')){
  items[1].card_type='';if(kind==='bannerloc1')items[0].banner_item[0].ad_banner='';else items[0].banner_item[0].ad_banner.extra.card.video='';
  ad=items[0].banner_item[1].static_banner;ad.request_id=marker;filters={'/ad_cb':'','/request_id':marker,'/is_ad':0};expectedFields=fields(ad,true,true);
 }else{ad=items[index].ad_info;ad.ad_cb=marker;ad.extra.card.title='mock自动化卡片';ad.request_id='business_card-'+marker;}
 const checks=kind==='mark'?[{id:'label',kind:'ui_text',description:'原 case 要求 text 精确等于广告mock自动化卡片',expected:'广告mock自动化卡片',textSource:'text'}]:events.map(event=>({id:'event_'+event,kind:'event_count',description:`同一测试对象 ${event} 恰好1次，并核对原 case 的字段子集`,target:'cm.bilibili.com/cm/api/fees/wise',direction:'request',field:'/uploads',eventFilters:{...filters,'/event':event},eventFields:expectedFields,eventFieldMode:'string',expected:1,operator:'equals'}));
 if(key==='feedcold')checks.unshift({id:'visible',kind:'ui_text',description:'原 case 等待广告mock自动化卡片出现',expected:'广告mock自动化卡片',textSource:'text'});
 const originalLine=sourceCode.slice(0,sourceCode.indexOf('def '+name+'(')).split('\n').length;
 const originalStart=sourceCode.indexOf('def '+name+'(');if(originalStart<0)throw new Error('Source case missing');const next=sourceCode.indexOf('\ndef ',originalStart+1);const excerpt=sourceCode.slice(originalStart,next<0?undefined:next).trim();
 sourceParts.push(`${name}\n来源 tests/ad/Android/test_feed_Android.py:${originalLine}\n${excerpt}\n基准 ${file} SHA256=${bytesHash(bytes)}\n`);
 const caseId='pegasus_'+key;
 cases.push({id:caseId,title:name.replace(/^test_/,''),goal:'按原 case 验收客户端行为，缺失采集或 fixture 未命中不得通过',steps:['部署本例独立 Mock 与本地监测回执，冷启动 App，不清理数据',`按原 case 的观察等待至少 ${waitMs}ms；不点击广告、不预约、不下载、不更改账号`,'读取完整事件批次和 UI，执行冻结检查'],sourceIds:['text'],checks:checks.map(c=>({...c,sourceIds:['text']})),constraints:['禁止点击广告、下载、预约、账号操作；本轮只做展示和曝光。','计费与监测回执由测试代理本地返回，不验证真实服务端接收。'],preconditions:[],unresolved:[]});
 const rules=[{id:'feed',host:'app.bilibili.com',path:'/x/v2/feed/index',method:'GET',protocol:'json',mode:'overlay',body},
 {id:'wise-local',host:'cm.bilibili.com',path:'/cm/api/fees/wise',method:'POST',protocol:'json',body:{code:0,message:''},required:false},
 {id:'mobile-local',host:'cm.bilibili.com',path:'/cm/api/conversion/mobile/v2',method:'POST',protocol:'json',body:{code:0,message:''},required:false},
 {id:'splash-list',host:'app.bilibili.com',path:'/x/v2/splash/list',method:'GET',protocol:'json',mode:'overlay',body:{data:{list:[]}},required:false},
 {id:'splash-show',host:'app.bilibili.com',path:'/x/v2/splash/show',method:'GET',protocol:'json',mode:'overlay',body:{data:{show:[]}},required:false}];
 const monitors=new Set();function collect(v){if(!v||typeof v!=='object')return;for(const [k,val] of Object.entries(v)){if(/^(show_url|show_urls|show_1s_urls|click_url|click_urls)$/.test(k))for(const url of Array.isArray(val)?val:[val])if(typeof url==='string')try{const u=new URL(url);if(['http:','https:'].includes(u.protocol))monitors.add(u.host+u.pathname)}catch{}collect(val)}}collect(body);
 for(const endpoint of monitors){const u=new URL('https://'+endpoint);rules.push({id:'monitor-'+rules.length,host:u.hostname,path:u.pathname,method:'GET',protocol:'json',body:{},required:false});}
 const scene=createScenario(project.id,name+' · 独立数据',rules,[],[caseId]);await store.put('scenarios',scene.id,scene,true);scenes.push(scene.id);
 records.push({caseId,name,sourceLine:originalLine,fixture:file,fixtureHash:bytesHash(bytes),marker,sceneId:scene.id,waitMs,uiReadyText:key==='feedcold'?'广告mock自动化卡片':null,assertionCount:checks.length});
}
const source=parseSource('天马10例原始用例与准备说明.md',Buffer.from(sourceParts.join('\n---\n')));const sourceId=id('source');await store.put('sources',sourceId,source,true);
const suite=SuiteSchema.parse({id:id('suite_pegasus10'),title:'天马10例：展示与曝光',projectId:project.id,sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases,coverage:[{sourceId:'text',caseIds:cases.map(c=>c.id),reason:'十条原始 case 与各自 fixture 来源完整保留；不执行旧框架'}]});await store.put('suites',suite.id,suite,true);
const plan={projectId:project.id,sourceId,suiteId:suite.id,sceneIds:scenes,records,sourceRevision:'ca0208e54ebe1e4f87f26ab9bf30e8aba08a95c7',status:'prepared-not-executed',adaptation:'Overlay mode recursively merges fixture objects into the actual gateway JSON and replaces arrays, retaining unspecified fields as the original jsonmerge workflow does. App compatibility is unverified until run. Batch event decoding counts every event, not only uploads[0].'};
await mkdir('artifacts',{recursive:true});await writeFile('artifacts/pegasus-ten-plan.json',JSON.stringify(plan,null,2));console.log(JSON.stringify({projectId:project.id,suiteId:suite.id,cases:cases.length,scenarios:scenes.length}));
