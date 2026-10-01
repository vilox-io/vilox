import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {CheckSchema,ProjectSchema,type InterceptionFailure,type Observation,type Device} from '../contracts.js';
import {evaluate} from '../oracles.js';
import {HostSessions} from '../sessions.js';
import {Service} from '../service.js';
import {Store,id} from '../store.js';
import {readInterceptionFailures} from '../traffic.js';
import {trafficPage} from '../reports.js';
import {windowNetwork} from '../check-window.js';

const failure:InterceptionFailure={id:'1234567890abcdef12345678',scenarioId:'s',host:'api.bilibili.com:443',kind:'tls_handshake',reason:'certificate_rejected',firstAt:'2026-09-29T12:00:00.000Z',lastAt:'2026-09-29T12:00:01.000Z',count:3};
const network={flows:[],inflight:0,droppedFlows:0,observedRequestsComplete:true,interceptionFailures:[failure]};
const count=(target:string)=>CheckSchema.parse({id:'zero',kind:'network_count',description:'no click requests',target,direction:'request',operator:'equals',expected:0});

test('a failed same-host handshake cannot prove zero requests, even with other successful captured traffic',()=>{
 const result=evaluate(count('https://api.bilibili.com/click'),undefined,network);
 assert.equal(result.verdict,'inconclusive');assert.deepEqual(result.evidenceIds,['intercept_'+failure.id]);assert.deepEqual((result.actual as any).interceptionFailures,[failure]);
 assert.equal(evaluate(count('/click'),undefined,network).verdict,'inconclusive');
 assert.equal(evaluate(count('https://unrelated.invalid/click'),undefined,network).verdict,'passed');
 const unknown={...network,interceptionFailures:[{...failure,host:'',reason:'diagnostic_limit' as const}]};
 assert.equal(evaluate(count('https://unrelated.invalid/click'),undefined,unknown).verdict,'inconclusive');
 const successful={id:'captured',scenarioId:'s',method:'GET',url:'https://api.bilibili.com/other',status:200,startedAt:failure.firstAt,complete:true};
 assert.equal(evaluate(count('https://api.bilibili.com/click'),undefined,{...network,flows:[successful]}).verdict,'inconclusive');
 assert.equal(evaluate({...count('https://api.bilibili.com/other'),operator:'gte',expected:1},undefined,{...network,flows:[successful]}).verdict,'passed');
 const hit={...successful,ruleId:'mock'};
 assert.equal(evaluate(CheckSchema.parse({id:'hit',kind:'mock_hit',description:'input delivered',ruleId:'mock',operator:'gte',expected:1}),undefined,{...network,flows:[hit]}).verdict,'passed');
 assert.equal(evaluate(CheckSchema.parse({id:'exact-hit',kind:'mock_hit',description:'exact number of hits',ruleId:'mock',operator:'equals',expected:1}),undefined,{...network,flows:[hit]}).verdict,'inconclusive');
});

test('advertising exposure channel failures remain inconclusive and native UI evidence remains independent',()=>{
 for(const kind of ['view_ad_exposure','feed_ad_exposure'] as const){
  const check=CheckSchema.parse({id:kind,kind,description:'identity and event evidence',...(kind==='feed_ad_exposure'?{ruleId:'feed'}:{target:'42'}),expected:{show:1}});
  assert.equal(evaluate(check,undefined,{...network,interceptionFailures:[{...failure,host:'cm.bilibili.com:443'}]}).verdict,'inconclusive');
 }
 const obs:Observation={id:'o',deviceId:'d',at:failure.lastAt,appId:'tv.danmaku.bili',width:100,height:100,tree:'',elements:[]};
 assert.equal(evaluate(CheckSchema.parse({id:'ui',kind:'foreground',description:'Bilibili foreground',expected:obs.appId}),obs,network).verdict,'passed');
});

test('historical desktop debug traffic retains and paginates archived handshake evidence',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-intercept-archive-')));await store.init();
 await store.put('runs','r',{id:'r',projectId:'p',status:'cancelled'});await store.put('runs/r','contract',{debug:true});
 await mkdir(store.file('runs','r','network'),{recursive:true});await writeFile(store.file('runs','r','network',`intercept_${failure.id}.json`),JSON.stringify(failure));
 const service=new Service(store);
 try{const result=await service.call('debug.traffic',{runId:'r'});assert.deepEqual(result.interceptionFailures,[failure]);assert.equal(result.total,0);assert.deepEqual(await readInterceptionFailures(store,'r'),[failure]);
  const attributed={...failure,attribution:'failure_time_only'};await writeFile(store.file('runs','r','network',`intercept_${failure.id}.json`),JSON.stringify(attributed));assert.deepEqual(await readInterceptionFailures(store,'r'),[attributed]);
  for(let i=0;i<3;i++){const f={...failure,id:String(i+1).padStart(24,'0')};await writeFile(store.file('runs','r','network',`intercept_${f.id}.json`),JSON.stringify(f));}
  const first=await trafficPage(store,'r',0,2),second=await trafficPage(store,'r',2,2);assert.equal(first.endpoints.length,0);assert.equal(first.nextOffset,2);assert.equal(second.nextOffset,null);assert.equal(first.interceptionFailures.length+second.interceptionFailures.length,4);assert.equal(first.counts.tlsHandshakeFailures,12);assert.match(first.scope,/not proof of the CONNECT origin scene/);
 }finally{await service.close();}
});

test('window boundaries exclude old failures without treating an unreadable channel as zero traffic',()=>{
 assert.equal(windowNetwork(network,Date.parse('2026-09-29T12:00:02Z')),undefined);
 assert.equal(evaluate(count('https://api.bilibili.com/click'),undefined,windowNetwork(network,Date.parse('2026-09-29T12:00:00.500Z'))).verdict,'inconclusive');
 const priorFlow={id:'old-flow',scenarioId:'s',method:'GET',url:'https://api.bilibili.com/other',status:200,startedAt:failure.firstAt,complete:true};
 const priorOverflow={...failure,host:'',reason:'diagnostic_limit' as const};
 const filtered=windowNetwork({...network,flows:[priorFlow],interceptionFailures:[priorOverflow],droppedInterceptionFailures:3},Date.parse('2026-09-29T12:00:02Z'));
 assert.equal(filtered?.droppedInterceptionFailures,0);assert.equal(filtered?.interceptionFailures?.length,0);assert.equal(filtered?.flows.length,0);
 assert.throws(()=>windowNetwork({...network,interceptionFailures:[{...failure,lastAt:'invalid'}]},0),/有效时间/);
});

test('sessions preserve diagnostics when every TLS connection failed before creating a flow',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-intercept-session-')));await store.init();
 const device:Device={id:'interception-fixture',name:'fixture',platform:'android',kind:'simulator',status:'device'};
 const observation=():Observation=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'tv.danmaku.bili',width:100,height:100,tree:'',elements:[]});
 let scenarioId='';
 const sessions=new HostSessions(store,undefined,()=>({device,launch:async()=>{},observe:async()=>observation(),act:async()=>{},startCapture:async()=>async()=>[]}),()=>({info:{proxy:'127.0.0.1:1'},activate:async(s:any)=>{scenarioId=s.id;},snapshot:async()=>({...network,scenarioId}),stop:async()=>{}} as any),()=>({attach:async()=>{},verify:async()=>{},restore:async()=>{}} as any));
 const check={...count('https://api.bilibili.com/click'),phase:'after_step' as const,stepIndex:0};
 try{const run=await sessions.create(ProjectSchema.parse({id:'p',name:'Bilibili',appId:'tv.danmaku.bili'}),device,[check],undefined,{configureDeviceProxy:true});assert.equal((await sessions.checkpoint(run.run.id,check.id)).verdict,'inconclusive');await sessions.cancel(run.run.id);}finally{await sessions.close();}
});
