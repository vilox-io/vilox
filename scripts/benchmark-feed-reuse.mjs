import {readFile,mkdir,symlink,writeFile} from 'node:fs/promises';
import {execFileSync} from 'node:child_process';
import {performance} from 'node:perf_hooks';
import path from 'node:path';
import {Store,id,digest} from '../dist/store.js';
import {startServer} from '../dist/server.js';
import {parseExactJSON} from '../dist/exact-json.js';
import {createFeedAdScenario} from '../dist/ad-fixtures.js';
import {patchValue,createScenario} from '../dist/scenarios.js';
import {readTraffic} from '../dist/traffic.js';
import {linkFeedAdExposure} from '../dist/ad-exposure.js';
const required=name=>{if(!process.env[name])throw Error(name+' required');return process.env[name]};
const home=required('MTEST_HOME'),serial=required('MTEST_DEVICE'),baseHome=required('MTEST_BASELINE_HOME'),ruleId=required('MTEST_BASELINE_RULE'),fixtureFile=required('MTEST_FIXTURE'),caHome=required('MTEST_CA_HOME');
await mkdir(home,{recursive:true});await symlink(caHome,path.join(home,'network')).catch(e=>{if(e.code!=='EEXIST')throw e});
const baseline=(await new Store(baseHome).list('baselines')).find(b=>b.rule.id===ruleId);if(!baseline)throw Error('Pinned baseline missing');
const fixture=parseExactJSON(await readFile(fixtureFile,'utf8')).data.items[0];const store=new Store(home),app=await startServer(home),service=app.service;
const device=(await service.call('devices')).find(d=>d.id===serial&&d.platform==='android'&&d.status==='device');if(!device)throw Error('Selected Android device unavailable');const projectId='feed-reuse-benchmark',runs=[];
const pid=()=>execFileSync('adb',['-s',serial,'shell','pidof','tv.danmaku.bili'],{encoding:'utf8'}).trim();
try{
 await service.call('project.save',{id:projectId,name:'广告展示 · 启动策略对比',appId:'tv.danmaku.bili',platform:'android',timeoutSeconds:90,maxActions:20});
 const source={name:'88卡启动策略对比',topics:[{id:'benchmark',text:'使用同一88卡素材和相同检查，对比重新启动与前台复用；每次独立测试标题与广告身份，显示标题并上报 show=1、strict_show=1。只验证展示和曝光，不点击、不改变账号状态。',path:['启动策略对比']}],images:{}};source.hash=digest(source);const sourceId=id('source');await store.put('sources',sourceId,source,true);
 for(const [index,mode] of ['restart','reuse'].entries()){
  const caseId='bench-'+mode,title='MTest启动对比'+(index?'B':'A'),body=structuredClone(baseline.rule.body);
  body.data.items=body.data.items.filter(item=>item.ad_info==null&&item.adInfo==null&&!String(item.card_goto??'').startsWith('ad_')&&!String(item.card_type??'').startsWith('cm')).slice(0,6);
  if(body.data.items.length<2)throw Error('Insufficient captured non-ad feed cards');
  const template=createFeedAdScenario({projectId,name:mode,baseline:{...baseline.rule,body},fixtureItem:fixture,fixtureSource:fixtureFile,fieldBasis:'Controlled local response for lifecycle benchmark; original source provenance retained',slotIndex:1,queryFields:{pull:'true',flush:'6',column:'2'},variantPatches:[{op:'replace',path:'/ad_info/extra/card/title',value:title}],caseIds:[caseId]});
  const injected=patchValue(body,template.rules[0].patches),rule={...template.rules[0],mode:'replace',patches:[],queryFields:{pull:'true'},body:injected};
  const scene=createScenario(projectId,'启动对比 '+mode,[rule,...template.rules.slice(1)],[],[caseId]);await store.put('scenarios',scene.id,scene,true);
  const suite=await service.call('suite.import',{sourceId,suite:{id:id('suite'),projectId,title:'启动策略 '+mode,sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:caseId,title:'88卡相同展示检查 '+mode,goal:source.topics[0].text,sourceIds:['benchmark'],execution:{launch:mode,reason:'本次明确比较 '+mode+'，其余业务断言一致',sourceIds:['benchmark']},steps:['进入推荐页并获得本次数据','观察测试标题','核对展示与有效曝光'],checks:[{id:'hit',kind:'mock_hit',ruleId:rule.id,description:'本次独立数据命中',operator:'gte',expected:1},{id:'title',kind:'ui_text',description:'当前测试标题',operator:'contains',expected:title},{id:'exposure',kind:'feed_ad_exposure',description:'本卡展示和有效曝光',ruleId:rule.id,adCardType:88,expected:{show:1,strict_show:1}}]}],coverage:[{sourceId:'benchmark',caseIds:[caseId],reason:'两个策略使用同一检查定义',disposition:'covered'}]}});
  const beforePid=pid(),start=performance.now();let runId,finished=false;
  try{
   const session=await service.call('session.case',{suiteId:suite.id,caseId,device,scenarioId:scene.id,captureNetwork:true,configureDeviceProxy:true});runId=session.run.id;
   if(mode==='reuse'){
    const observation=await service.call('session.observe',{runId,screenshot:false});
    if(observation.appId!=='tv.danmaku.bili'||observation.treeError||!observation.elements.some(e=>['推荐','For You'].includes(e.text)&&e.bounds[1]<observation.height*.3))throw Error('Reuse prerequisite: recommendation page not verified');
    await service.call('session.act',{runId,action:{type:'swipe',observationId:observation.id,fromX:.5,fromY:.35,toX:.5,toY:.8,durationMs:450}});
   }
   const deadline=performance.now()+25000;let observed=false;
   while(performance.now()<deadline){const flows=await readTraffic(store,runId);const links=linkFeedAdExposure(flows);if(links.some(link=>link.events.some(e=>e.event==='show')&&link.events.some(e=>e.event==='strict_show'))){observed=true;break;}await new Promise(r=>setTimeout(r,300));}
   const run=await service.call('session.finish',{runId});finished=true;const afterPid=pid();const events=await store.events(runId);
   const result={mode,runId,elapsedMs:Math.round(performance.now()-start),beforePid,afterPid,processReused:beforePid===afterPid,launch:events.find(e=>e.type==='app_launched')?.data,eventsObserved:observed,verdict:run.verdict,checks:run.results.flatMap(r=>r.checks).map(c=>({id:c.checkId,verdict:c.verdict,reason:c.reason}))};runs.push(result);console.log(JSON.stringify(result));if(run.verdict!=='passed')throw Error('Benchmark checks did not pass; comparison stopped');if(mode==='reuse'&&!result.processReused)throw Error('App process changed during reuse sample');
  }finally{if(runId&&!finished)await service.call('session.cancel',{runId});}
 }
}finally{await app.close();await writeFile(path.join(home,'startup-comparison.json'),JSON.stringify({runs,scope:'display/exposure subset; one pair is not a general performance benchmark'},null,2));}
