import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash,randomUUID} from 'node:crypto';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {startServer} from '../dist/server.js';
import {readTraffic} from '../dist/traffic.js';
import {createFeedAdScenario} from '../dist/ad-fixtures.js';
import {RuleSchema,SuiteSchema} from '../dist/contracts.js';
import {parseExactJSON} from '../dist/exact-json.js';
import {digest} from '../dist/store.js';
import {adbPath} from '../packages/device/dist/index.js';
import {ObservationUnavailableError} from '../packages/device/dist/errors.js';

// Explicit local inputs: the home must contain the already approved simulator
// CA and predecessor capture. This harness never installs or changes trust.
const [homeArg,baselineRunId,fixtureArg,outputArg]=process.argv.slice(2);
assert.equal(process.argv.length,6);
const home=path.resolve(homeArg),output=path.resolve(outputArg),serial='emulator-5560';
await mkdir(output,{mode:0o700});
const exec=promisify(execFile),adb=await adbPath(),adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:20000,maxBuffer:1<<20})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');
const originalProxy=await adbCall(['shell','settings','get','global','http_proxy']);
assert.ok(['null',':0',''].includes(originalProxy),'An existing proxy owner must not be replaced');
const reverses=async()=>(await adbCall(['reverse','--list'])).split('\n').filter(Boolean).sort(),originalReverse=await reverses();
const marker='mtest-'+randomUUID(),title='MTest 三卡验收 '+marker.slice(-8),caseId='feed-card-ui-events',sourceId='source-feed-contract';
const report={scope:'Actual Bilibili Android simulator: frozen source-backed three-card Mock, native UI, owned local H5 destination and exact wise show/strict_show/click. No account, purchase, physical device, trust installation or full-placement verdict.',serial,baselineRunId,marker,title,phases:[],cleanupErrors:[],passed:false,closed:false};
let backend,runId,landing,port,reverseOwned=false;const landingRequests=[];
const phase=text=>{report.phases.push(text);console.log(JSON.stringify({phase:text}));};
async function call(method,input){return backend.service.call(method,input);}
try{
 landing=createServer((req,res)=>{if(req.url!==`/landing/${marker}`){res.writeHead(404).end();return;}landingRequests.push({method:req.method,path:req.url,at:new Date().toISOString()});res.writeHead(200,{'Content-Type':'text/html; charset=utf-8','Cache-Control':'no-store'}).end(`<!doctype html><meta name="viewport" content="width=device-width"><title>${title}</title><h1>${title}</h1><p>本机广告验收页</p>`);});
 await new Promise((resolve,reject)=>{landing.once('error',reject);landing.listen(0,'127.0.0.1',resolve);});port=landing.address().port;
 const endpoint='tcp:'+port;assert.ok(!originalReverse.some(value=>value.split(/\s+/)[1]===endpoint));
 await writeFile(path.join(output,'reverse-intent.json'),JSON.stringify({serial,endpoint,marker})+'\n',{flag:'wx',mode:0o600});
 await adbCall(['reverse','--no-rebind',endpoint,endpoint]);reverseOwned=true;
 backend=await startServer(home);
 const predecessor=(await readTraffic(backend.service.store,baselineRunId)).filter(f=>f.method==='GET'&&f.url.split('?')[0]==='https://app.bilibili.com/x/v2/feed/index'&&f.complete&&!f.error&&!f.truncated&&!f.decodeError&&f.status===200&&f.responseJson);
 const feed=predecessor.find(f=>new URL(f.url).searchParams.get('pull')==='true'&&new URL(f.url).searchParams.get('idx')==='0');assert.ok(feed,'A complete captured initial feed response is required');
 const items=feed.responseJson.data.items,slotIndex=items.findIndex((item,i)=>i>0&&i<4&&item.idx!==undefined&&item.ad_info==null&&item.adInfo==null);assert.ok(slotIndex>0,'A visible ad-free slot with a captured cursor is required');
 const raw=await readFile(path.resolve(fixtureArg)),fixtureHash=createHash('sha256').update(raw).digest('hex');
 assert.equal(fixtureHash,'7357e00cdfe3e3e8e98dccf66671c26a2de2dd824959a7bde9ecda01cfd2d04d','Reviewed fixture identity changed');
 const fixture=parseExactJSON(raw.toString('utf8'),false).data.items[1];assert.equal(fixture.ad_info.card_type,3);
 const project=await call('project.save',{id:'bili-feed-acceptance',name:'Bilibili 三卡实际验收',platform:'android',appId:'tv.danmaku.bili',maxActions:20,timeoutSeconds:300});
 const baseline=RuleSchema.parse({id:'rule_feed_'+randomUUID().replaceAll('-',''),host:'app.bilibili.com',path:'/x/v2/feed/index',method:'GET',protocol:'json',mode:'json_patch',body:feed.responseJson,status:200,required:true});
 const variantPatches=[{op:'replace',path:'/ad_info/extra/card/title',value:title},{op:'replace',path:'/ad_info/extra/card/jump_url',value:`http://127.0.0.1:${port}/landing/${marker}`},...['show_urls','show_1s_urls','click_urls'].map(field=>({op:'replace',path:'/ad_info/extra/'+field,value:[]}))];
 const scene=createFeedAdScenario({projectId:project.id,name:title,baseline,fixtureItem:fixture,fixtureSource:path.resolve(fixtureArg)+'#sha256='+fixtureHash,fieldBasis:'Gradation ca0208e54ebe1e4f87f26ab9bf30e8aba08a95c7 rules_store.改写推荐卡V2 and test_feed_Android three-card exposure; KNTR AdInfo request_id/ad_cb and FeeReporter show/strict_show/click. The landing URL and third-party tracking arrays are explicitly isolated for this acceptance.',slotIndex,queryFields:{pull:'true',idx:'0'},caseIds:[caseId],marker,variantPatches});
 await backend.service.store.put('scenarios',scene.id,scene,true);
 const suite=SuiteSchema.parse({id:'suite_'+randomUUID().replaceAll('-',''),title:'三卡 UI 与展点实际验收',projectId:project.id,sourceHash:digest({fixtureHash,baselineRunId,flowId:feed.id,variantPatches}),sourceName:'Reviewed three-card contract and simulator capture',createdAt:new Date().toISOString(),coverage:[{sourceId,caseIds:[caseId],reason:'Exact native title, Mock receipt and correlated wise events'}],cases:[{id:caseId,title:'三卡曝光及本机 H5 点击',goal:'固定三卡卡面与同一注入身份的展点及本机落地请求',steps:['等待原生标题并核对卡面','点击一次标题并采集事件窗口'],sourceIds:[sourceId],execution:{launch:'restart',reason:'Initial pull request is selected and the Mock must be active before the cold launch',sourceIds:[sourceId]},checks:[{id:'card',kind:'ui_text',expected:title,description:'独立原生观察中三卡标题可见',phase:'after_step',stepIndex:0,sourceIds:[sourceId],requiresMock:true},{id:'hit',kind:'mock_hit',ruleId:baseline.id,expected:1,operator:'gte',description:'被测 App 实际收到对应 Mock 响应',sourceIds:[sourceId]},{id:'events',kind:'feed_ad_exposure',ruleId:baseline.id,adCardType:3,expected:{show:1,strict_show:1,click:1},description:'同一注入卡身份的曝光、严格曝光与点击各一次',sourceIds:[sourceId]}]}]});
 await backend.service.store.put('suites',suite.id,suite,true);
 report.contract={suiteId:suite.id,sceneId:scene.id,sceneHash:scene.hash,fixture:path.resolve(fixtureArg),fixtureHash,baselineFlowId:feed.id,baselineResponseHash:digest(feed.responseJson),slotIndex,queryFields:{pull:'true',idx:'0'},variantPatches};
 await writeFile(path.join(output,'frozen-contract.json'),JSON.stringify({suite,contract:report.contract})+'\n',{flag:'wx',mode:0o600});phase('Actual captured ad-free slot, pinned fixture and immutable expectations frozen before launch');
 const started=await call('session.case',{suiteId:suite.id,caseId,device:{id:serial,platform:'android',kind:'simulator',name:'Selected Android emulator',status:'device'},scenarioId:scene.id,captureNetwork:true,configureDeviceProxy:true});runId=started.run.id;report.runId=runId;
 const readyDeadline=Date.now()+30000;let ready=false;
 while(Date.now()<readyDeadline){try{const observed=await call('session.observe',{runId,screenshot:false});if(observed.elements.filter(e=>e.text===title).length===1){ready=true;break;}}catch(error){if(!(error instanceof ObservationUnavailableError))throw error;}await new Promise(resolve=>setTimeout(resolve,100));}
 assert.ok(ready,'The cold launch did not render the unique card title within 30 seconds');
 const visible=await call('session.check',{runId,checkId:'card'});assert.equal(visible.verdict,'passed',visible.reason);phase('Fresh native UI and the frozen card checkpoint confirmed the actual injected title');
 const click=await call('session.batch',{runId,steps:[{type:'tap',selector:{text:title},timeoutMs:5000}]});assert.equal(click.status,'completed',click.reason);phase('One freshly selected native click dispatched; no click replay');
 // Explicit observation window for exact event counts, not a mutation retry.
 await new Promise(resolve=>setTimeout(resolve,15000));
 const snapshot=await backend.service.sessions.get(runId).network.snapshot();report.capture={flows:snapshot.flows.length,droppedFlows:snapshot.droppedFlows,observedRequestsComplete:snapshot.observedRequestsComplete,interceptionFailures:snapshot.interceptionFailures};
 assert.equal(snapshot.droppedFlows,0);assert.equal(snapshot.observedRequestsComplete,true);assert.ok(landingRequests.some(r=>r.method==='GET'),'The actual App click must reach the owned landing page');report.landingRequests=landingRequests;
 const run=await call('session.finish',{runId});report.verdict=run.verdict;report.results=run.results;report.cleanup=run.cleanup;assert.equal(run.verdict,'passed');assert.equal(run.cleanup.status,'complete');runId=undefined;
 const archived=await readTraffic(backend.service.store,report.runId);report.archivedFlowIds=archived.filter(f=>f.ruleId===baseline.id||f.ruleId===baseline.id+'_wise_ack').map(f=>({id:f.id,ruleId:f.ruleId,complete:f.complete,status:f.status}));phase('Frozen Mock/UI/event checks passed and exact evidence remained available after cleanup');report.passed=true;
}catch(error){report.error=String(error.stack??error).replaceAll(backend?.token??'NO_TOKEN','[redacted]');}
finally{
 for(const close of [()=>runId&&call('session.cancel',{runId}),()=>backend?.close(),()=>landing&&new Promise((resolve,reject)=>landing.close(e=>e?reject(e):resolve()))])try{await close();}catch(error){report.cleanupErrors.push(String(error));}
 if(reverseOwned)try{assert.ok((await reverses()).some(value=>{const parts=value.split(/\s+/);return parts[1]==='tcp:'+port&&parts[2]==='tcp:'+port;}),'Owned reverse changed; do not delete another route');await adbCall(['reverse','--remove','tcp:'+port]);}catch(error){report.cleanupErrors.push(String(error));}
 try{assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);assert.deepEqual(await reverses(),originalReverse);report.routesRestored=true;}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,verdict:report.verdict,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
