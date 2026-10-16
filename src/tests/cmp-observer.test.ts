import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {request as httpRequest} from 'node:http';
import {CheckSchema,createScenario,evaluate,ProjectSchema,RuleSchema,RunSpecSchema,TestPlanSchema,RunCoordinator,validateScenario,WrightCorePolicy,waitForLocators,type NetworkObservation} from '@vilox/wright';
import {BilibiliProfile} from '@vilox/profile-bilibili';
import {ObservationUnavailableError,ActionRejectedError,resolveFresh,parseIpsCrash,parseAndroidCrashLog,encodePng,type Driver,type DeviceAllocator} from '@vilox/device/integration';
import type {Device,Element,Observation} from '@vilox/device/protocol';
import {IosDriver} from '../../packages/device/dist/ios-wda.js';
import {Store} from '../store.js';
import {NetworkWorker} from '../network.js';

const device:Device={id:'cmp-observer-fixture',name:'Fixture',platform:'ios',kind:'simulator',status:'device'},appId='dev.vilox.demo';
const element:Element={id:'button',nativeId:'native-button',resourceId:'claim',text:'Claim',description:'Claim',className:'Button',enabled:true,visible:true,clickable:true,bounds:[20,40,140,140]};
const frame=(node=element):Observation=>({id:'obs_'+crypto.randomUUID(),deviceId:device.id,appId,at:new Date().toISOString(),width:200,height:250,tree:'{}',treeComplete:true,treeSource:'vilox-wda',elements:[node]});

test('fifty prepared presets cross the real worker API without changing the frozen Scenario or discarding traffic',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-cmp-mock-')),store=new Store(root);await store.init();const worker=new NetworkWorker(store,'cmp_mock',{upstreamEnv:async()=>({})});
 const scenario=createScenario('cmp_review','Prepared Search presets',Array.from({length:50},(_,index)=>RuleSchema.parse({id:'preset_'+index,enabled:index===0,host:'fixture.invalid',path:'/search',method:'GET',body:{preset:index,shapes:[{ty:'rc',s:{k:[16,16]},p:{k:[0,0]}}]}}))),before=structuredClone(scenario);
 const read=async()=>{const destination=new URL('http://'+worker.info!.proxy);return new Promise<string>((resolve,reject)=>{const request=httpRequest({hostname:destination.hostname,port:destination.port,path:'http://fixture.invalid/search',headers:{Connection:'close'}},response=>{const chunks:Buffer[]=[];response.on('data',chunk=>chunks.push(Buffer.from(chunk)));response.on('error',reject);response.on('end',()=>resolve(Buffer.concat(chunks).toString()));});request.on('error',reject);request.setTimeout(5000,()=>request.destroy(Error('Mock fixture timed out')));request.end();});};
 try{
  await worker.activate(scenario,'core');assert.equal(JSON.parse(await read()).preset,0);
  await worker.setRulesEnabled([{ruleId:'preset_0',enabled:false},{ruleId:'preset_49',enabled:true}]);const wire=await read();assert.equal(JSON.parse(wire).preset,49);assert.ok(wire.indexOf('"ty"')<wire.indexOf('"s"'),'Lottie shape field order reaches the wire unchanged');
  await assert.rejects(worker.setRulesEnabled([{ruleId:'preset_49',enabled:false},{ruleId:'missing',enabled:true}]),/unknown Mock rule/);assert.equal(JSON.parse(await read()).preset,49);
  const current=await worker.snapshot(),history=await worker.history();assert.equal(current.flows.length,3);assert.equal(current.ruleEndpoints?.preset_0?.enabled,false);assert.equal(current.ruleEndpoints?.preset_49?.enabled,true);assert.equal(history.scope,'retained-history');assert.equal(history.flows.length,3);assert.equal(new Set(current.flows.map(flow=>flow.configurationRevision)).size,2);assert.deepEqual(scenario,before);assert.doesNotThrow(()=>validateScenario(scenario));
  const check=CheckSchema.parse({id:'mock',kind:'mock_hit',description:'Bind active input',target:'fixture.invalid/search',ruleRef:'scenario'}),event=CheckSchema.parse({id:'click',kind:'event_count',description:'Bind click input identity',target:'https://cm.bilibili.com/cm/api/fees/wise',direction:'request',field:'/uploads',expected:1,fieldRefs:[{into:'eventFilters',field:'/preset',fromRule:'fixture.invalid/search',inputField:'/preset'}]});
  const bound=new BilibiliProfile().bindChecks([check,event],scenario);assert.equal(bound[0]!.ruleId,'preset_0');assert.equal(bound[1]!.eventFilters?.['/preset'],0,'Frozen checks use the active preset in their frozen Scenario');
 }finally{await worker.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('network verdicts separate exact rule hosts, proved lower bounds and incomplete windows',()=>{
 const flow={id:'a'.repeat(24),scenarioId:'search',ruleId:'search_mock',method:'POST',url:'https://grpc.biliapi.net/example.Search/Find',status:200,startedAt:new Date().toISOString(),requestComplete:true,complete:true};
 const network:NetworkObservation={flows:[flow],inflight:0,droppedFlows:0,observedRequestsComplete:true,ruleEndpoints:{search_mock:{host:'grpc.biliapi.net',path:'/example.Search/Find',method:'POST',enabled:true}},interceptionFailures:[{id:'b'.repeat(24),scenarioId:'search',host:'vcode-api.vivo.com.cn:443',kind:'tls_handshake',reason:'certificate_rejected',firstAt:new Date().toISOString(),lastAt:new Date().toISOString(),count:1}]};
 const check=CheckSchema.parse({id:'mock',kind:'mock_hit',description:'Exact search Mock',target:'search_mock',ruleId:'search_mock',expected:1,operator:'equals'});
 assert.equal(evaluate(check,undefined,network).verdict,'passed');
 assert.equal(evaluate(check,undefined,{...network,interceptionFailures:network.interceptionFailures!.map(f=>({...f,host:'grpc.biliapi.net:443'}))}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...network,observedRequestsComplete:false}).verdict,'inconclusive');
 assert.equal(evaluate({...check,operator:'gte'},undefined,{...network,observedRequestsComplete:false,droppedFlows:9,inflight:1,droppedInterceptionFailures:1}).verdict,'passed');
 assert.equal(evaluate({...check,operator:'gte'},undefined,{...network,archiveError:'write failed'}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...network,flows:[flow,{...flow,id:'c'.repeat(24),ruleId:undefined,complete:false}],inflight:1}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...network,flows:[flow,{...flow,id:'c'.repeat(24),ruleId:undefined,url:'https://other.invalid/upload',complete:false}],inflight:1}).verdict,'passed');
 assert.equal(evaluate(CheckSchema.parse({id:'zero',kind:'network_count',description:'No requests',target:'https://grpc.biliapi.net/example.Search/Find',expected:0,operator:'equals'}),undefined,{...network,flows:[],observedRequestsComplete:false}).verdict,'inconclusive');
});

test('animated iOS targets require the same native identity and a shared unoccluded region',async()=>{
 const before=frame(),moved={...element,bounds:[30,50,130,130] as Element['bounds']},after=frame(moved);
 assert.throws(()=>resolveFresh(element,before,after),/Target/);
 assert.equal(resolveFresh(element,before,after,'touch').nativeId,element.nativeId);
 for(const changed of [{...moved,nativeId:'replacement'},{...moved,visible:false},{...moved,enabled:false},{...moved,bounds:[150,150,190,190] as Element['bounds']}])assert.throws(()=>resolveFresh(element,before,frame(changed),'touch'),ActionRejectedError);
 let reads=0,taps=0;
 const native={call:async(method:string,route:string,body?:any)=>{
  if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-button'}]};if(route.endsWith('/element/native-button/rect'))return{value:{x:32,y:52,width:96,height:76}};
  if(route.endsWith('/wda/element/native-button/tap')){assert.equal(method,'POST');assert.equal(body.x+32,80);assert.equal(body.y+52,90);taps++;return{value:null};}
  throw Error('Unexpected route '+route);
 },close:async()=>{}};
 const driver=new IosDriver(device,async()=>native);
 try{await driver.launch(appId);driver.observe=async()=>frame(moved);await driver.act({type:'tap',elementId:element.id,observationId:before.id},before);assert.equal(taps,1);
  const result=await waitForLocators(async()=>frame(++reads%2?element:moved),[{resourceId:'claim'}],{appId,timeoutMs:1000,actionable:true,interaction:'touch'});assert.equal(result.elements[0]!.nativeId,element.nativeId);assert.equal(reads,2);
 }finally{await driver.close();}
});

test('iOS keeps a current native tree but discards a screenshot spanning changing UI',async()=>{
 let snapshots=0;
 const source=()=>({type:'Application',rect:{x:0,y:0,width:++snapshots===1?200:250,height:snapshots===1?250:200},children:[{type:'StaticText',label:'Counter '+snapshots,rect:{x:20,y:40,width:100,height:20},visible:true,enabled:true}],viloxSnapshot:{scope:'app-accessibility-snapshot',complete:true,nodeCount:2,depthLimit:50,childLimit:100,rawValueSource:'xctest-paired-raw-values-v2',rawValuesComplete:true}});
 const native={call:async(_method:string,route:string)=>{
  if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.includes('/source?'))return{value:source()};if(route.endsWith('/screenshot'))return{value:encodePng(200,250,Buffer.alloc(200*250*4,255)).toString('base64')};throw Error('Unexpected route '+route);
 },close:async()=>{}};
 const driver=new IosDriver(device,async()=>native);
 try{await driver.launch(appId);await assert.rejects(driver.observe(),ObservationUnavailableError);const value=await driver.observe({screenshot:false,completeTree:true});assert.equal(value.screenshot,undefined);assert.equal(value.treeComplete,true);assert.equal(value.width,250);assert.equal(value.height,200);assert.ok(value.elements.some(node=>node.description==='Counter 3'));}finally{await driver.close();}
});

test('iOS null-label native input and touch bind their UUID and still reject replacement or unsafe movement',async()=>{
 for(const className of ['TextView','Other'] as const)for(const mode of ['stable','replacement','moved'] as const){
  const input=className==='TextView';let text='Vilox验收ios';const mutations:string[]=[],rect=input?{x:67,y:45,width:217,height:48}:{x:12,y:47,width:366,height:208};
  const source=()=>({type:'Application',nativeId:'native-app',rect:{x:0,y:0,width:390,height:844},children:[{type:className,nativeId:'native-field',label:null,rawIdentifier:null,rawValue:input?text:null,value:input?text:null,hasKeyboardFocus:input,isVisible:true,isEnabled:true,rect}],viloxSnapshot:{scope:'app-accessibility-snapshot',complete:true,nodeCount:2,depthLimit:50,childLimit:100,rawValueSource:'xctest-paired-raw-values-v2',rawValuesComplete:true}});
  const native={call:async(method:string,route:string,body?:any)=>{
   if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
   if(route.includes('/source?'))return{value:source()};
   if(route.endsWith('/elements')){
    // WDA wdLabel is null for an unlabelled TextView; NSPredicate null != "".
    const terms=body.value.split(' AND ').map((term:string)=>{const match=/^(type|label|name) == (".*")$/.exec(term);if(!match)throw Error('Unexpected native predicate '+term);return{key:match[1]!,value:JSON.parse(match[2]!)};});
    const candidates=[...(mode==='replacement'?[]:[{ELEMENT:'native-field',type:'XCUIElementType'+className,label:null,name:null}]),{ELEMENT:'other-field',type:'XCUIElementType'+className,label:null,name:null}];
    return{value:candidates.filter(candidate=>terms.every((term:{key:string;value:string})=>(candidate as any)[term.key]===term.value))};
   }
   if(route.endsWith('/rect'))return{value:{...rect,x:rect.x+(mode==='moved'?(input?10:1000):0)}};
   if(route.endsWith('/element/native-field/clear')){assert.equal(method,'POST');mutations.push('clear');text='';return{value:null};}
   if(route.endsWith('/element/native-field/value')){assert.equal(method,'POST');mutations.push('value');text+=body.text;return{value:null};}
   if(route.endsWith('/wda/element/native-field/tap')){assert.equal(method,'POST');assert.equal(body.x,rect.width/2);assert.equal(body.y,rect.height/2);mutations.push('tap');return{value:null};}
   throw Error('Unexpected WDA request '+route);
  },close:async()=>{}};
  const driver=new IosDriver(device,async()=>native);
  try{await driver.launch(appId);const before=await driver.observe({screenshot:false}),field=before.elements.find(e=>e.nativeId==='native-field')!,action=input?{type:'fill' as const,elementId:field.id,observationId:before.id,text:'Vilox new search'}:{type:'tap' as const,elementId:field.id,observationId:before.id};
   if(mode==='stable'){await driver.act(action,before);if(action.type==='fill')assert.equal(text,action.text);assert.deepEqual(mutations,input?['clear','value']:['tap']);}
   else{await assert.rejects(driver.act(action,before),ActionRejectedError);assert.deepEqual(mutations,[]);}
  }finally{await driver.close();}
 }
});

test('native crash parsers bind App, PID and time without claiming a fatal log proves process exit',()=>{
 const at=Date.parse('2026-10-09T10:52:35.337Z'),epoch=(at/1000).toFixed(3),log=[`${epoch} 11410 11845 E AndroidRuntime: FATAL EXCEPTION: main`,`${epoch} 11410 11845 E AndroidRuntime: Process: tv.danmaku.bili, PID: 11410`,`${epoch} 11410 11845 E AndroidRuntime: java.lang.NullPointerException: missing animation`].join('\n');
 const records=parseAndroidCrashLog(log,'tv.danmaku.bili',at-1,at+1);assert.equal(records.length,1);assert.equal(records[0]!.pid,11410);assert.equal(records[0]!.processExitConfirmed,false);assert.equal(parseAndroidCrashLog(log,'foreign.app',at-1,at+1).length,0);assert.equal(parseAndroidCrashLog(log,'tv.danmaku.bili',at+1,at+2).length,0);assert.equal(parseAndroidCrashLog(log.replace('PID: 11410','PID: 999'),'tv.danmaku.bili',at-1,at+1).length,0);
 const text=JSON.stringify({bundleID:appId})+'\nDate/Time: 2026-10-09 18:52:35.337 +0800\nLaunch Time: 2026-10-09 18:50:00.000 +0800\nProcess: ViloxDemo [42]\nIdentifier: '+appId+'\nPath: /private/ViloxDemo.app/ViloxDemo\nException Type: EXC_BAD_ACCESS\n';
 assert.equal(parseIpsCrash(text,appId)!.timestamp,new Date(at).toISOString());assert.equal(parseIpsCrash(text,'foreign.app'),undefined);assert.equal(parseIpsCrash(JSON.stringify({bundleID:'foreign.app'})+'\nDate/Time: incomplete unrelated report',appId),undefined);assert.throws(()=>parseIpsCrash(text.replace('Process: ViloxDemo [42]','Process: ViloxDemo [?]'),appId),/incomplete/);assert.throws(()=>parseIpsCrash(text.replace('Identifier: '+appId,'Identifier: foreign.app'),appId),/identities conflict/);
});

test('enabled native diagnostics fail a UI-passing case on fatal evidence and keep the next case window separate',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-cmp-diagnostics-')),store=new Store(root);await store.init();
 const selected:Device={...device,platform:'android'},now=()=>new Date().toISOString();let diagnostics=0,log='';
 const driver:Driver={device:selected,launch:async()=>({mode:'activated'}),observe:async()=>{await new Promise(resolve=>setTimeout(resolve,5));if(!diagnostics){const epoch=(Date.now()/1000).toFixed(3);log=[`${epoch} 42 42 E AndroidRuntime: FATAL EXCEPTION: main`,`${epoch} 42 42 E AndroidRuntime: Process: ${appId}, PID: 42`,`${epoch} 42 42 E AndroidRuntime: java.lang.IllegalArgumentException: Width must be nonnegative`].join('\n');}return{...frame(),deviceId:selected.id};},act:async()=>{},close:async()=>{},createRecording:()=>{throw Error('Video capture is disabled');},platformTransport:{platform:'android',shell:async args=>{if(args[0]==='date')return Buffer.from(String(Date.now())+'+0000');if(args[0]==='dumpsys')return Buffer.from('ACTIVITY MANAGER PROCESS EXIT INFO\npackage: '+appId+'\n');if(args[0]==='logcat'){diagnostics++;return Buffer.from(log);}throw Error('Unexpected native read '+args.join(' '));},adb:async()=>{throw Error('Unexpected ADB mutation');}}};
 const allocator:DeviceAllocator={list:async()=>[selected],open:()=>driver,acquire:async()=>async()=>{}};
 const project=ProjectSchema.parse({id:'cmp_review',name:'CMP observer',platform:'android',appId,updatedAt:now()}),plan=TestPlanSchema.parse({id:'cmp_plan',requestId:'cmp_request',projectId:project.id,project:{appId,platform:'android',profileId:project.profileId},title:'Crash verdict',sourceHash:'a'.repeat(64),createdAt:now(),cases:['first','second'].map(id=>({id,title:id,goal:'Check foreground',steps:[{id:'observe_'+id,title:'Observe',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'foreground_'+id,kind:'foreground',description:'Foreground App',expected:appId}]}))});
 const spec=RunSpecSchema.parse({id:'cmp_run',projectId:project.id,planId:plan.id,caseIds:['first','second'],deviceId:selected.id,appId,platform:'android',diagnostics:{crashes:true},captureNetwork:false,captureVideo:false,createdAt:now()});
 try{const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator}).run(spec,project,plan);assert.equal(report.verdict,'failed');assert.equal(report.caseResults[0]!.checks[0]!.verdict,'passed');assert.equal(report.caseResults[0]!.verdict,'failed');assert.equal(report.caseResults[1]!.verdict,'passed');assert.equal(diagnostics,2);const events=await store.events(report.attemptId);assert.equal((events.find(event=>event.type==='case_completed'&&(event.data as any).caseId==='first')!.data as any).verdict,'failed');}finally{store.close();await rm(root,{recursive:true,force:true});}
});
