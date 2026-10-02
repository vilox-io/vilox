import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdir,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import {AppFilePushLedger} from '@vela/device/integration';
import {Missions,type Mission} from '../missions.js';
import {androidInstalledApkIdentity} from '../../packages/device/dist/android-app-identity.js';
import {Store,id,digest} from '../store.js';
import {ProjectSchema,SuiteSchema,type Device} from '../contracts.js';
import {HostSessions} from '../sessions.js';
import {DeviceLock,type Driver} from '../devices.js';
import {Service} from '../service.js';
import {startServer} from '../server.js';
import {acquireServiceLease} from '../service-lease.js';
import {importAppBuild} from '../app-builds.js';
import {resolveBuildSelection,freezeBuildSelection,taskBuildSelection,assertRunBuild,sameBuildSelection,type BuildSelection} from '../app-build-binding.js';
import {freezeExecution} from '../execution-package.js';
import {recordReplay,runReplay} from '../verified-replay.js';
import {completedTaskVerdict} from '../task-result.js';
import {VersionRuns} from '../version-runs.js';
import {importedBuildFixture,installedAndroid,simulatorBundle,simulatorManifest,seedVersionWork} from './support/selected-build-fixtures.js';

const device:Device={id:'selected-synthetic',name:'In-memory driver only',platform:'android',kind:'simulator',status:'device'};
const gate=()=>{let release!:()=>void;const promise=new Promise<void>(resolve=>release=resolve);return{promise,release};};
async function until<T>(read:()=>Promise<T>,ready:(value:T)=>boolean){for(let i=0;i<200;i++){const value=await read();if(ready(value))return value;await new Promise(r=>setTimeout(r,5));}throw Error('Synthetic fixture did not reach expected state');}
function fakeDriver(selected:BuildSelection,overrides:Partial<Driver>={}):Driver{
 return{device,appIdentity:async()=>installedAndroid(selected),runtimeContext:async()=>({os:'synthetic',display:'100x100',locale:'fixture'}),launch:async()=>{},act:async()=>{},startCapture:async()=>async()=>[],close:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'tv.danmaku.bili',width:100,height:100,tree:'<synthetic/>',elements:[{id:'ready',text:'ready',description:'',resourceId:'ready',className:'Text',clickable:false,bounds:[0,0,80,40]}]}),...overrides};
}

test('Android strong identity is read-only, current-user explicit, monolithic and stable across bounded reads',async()=>{
 const apk='/data/app/fixture/base.apk',hash='a'.repeat(64),dump=(version='42')=>`versionCode=${version} minSdk=23\nversionName=1.2\nlastUpdateTime=2026-10-02\nUser 10: installed=true\npkgFlags=[ DEBUGGABLE ]`;
 for(const mode of ['valid','split','missing','relative','traversal','bad-hash','wrong-hash-path','user-change','stat-change','path-change','version-change','duplicate-version','oversized']){
  const calls:string[][]=[];let users=0,stats=0,paths=0,dumps=0;
  const shell=async(args:string[])=>{calls.push(args);let value='';
   if(args[0]==='am')value=mode==='user-change'&&++users===2?'11':'10';
   else if(args[0]==='dumpsys'){dumps++;value=dump(mode==='version-change'&&dumps===2?'43':'42');if(mode==='duplicate-version')value+='\nversionCode=42';if(mode==='oversized')value='x'.repeat(1024*1024+1);}
   else if(args[0]==='pm'){paths++;assert.deepEqual(args.slice(0,4),['pm','path','--user','10']);value=mode==='split'?`package:${apk}\npackage:/data/app/fixture/split.apk`:mode==='missing'?'':mode==='relative'?'package:base.apk':mode==='traversal'?'package:/data/../base.apk':`package:${mode==='path-change'&&paths===2?'/data/app/new/base.apk':apk}`;}
   else if(args[0]==='stat')value=mode==='stat-change'&&++stats===2?'1:2:99:4:6':'1:2:99:4:5';
   else if(args[0]==='sha256sum')value=mode==='bad-hash'?'not-a-hash':`${hash}  ${mode==='wrong-hash-path'?'/data/app/foreign.apk':apk}`;
   else throw Error('Mutation or unexpected command: '+args.join(' '));return Buffer.from(value);
  };
  if(mode==='valid'){const result=await androidInstalledApkIdentity(shell,'tv.danmaku.bili');assert.equal(result.currentUser,'10');assert.equal(result.apkSha256,hash);assert.equal(result.proof,'installed-apk-sha256');}
  else await assert.rejects(androidInstalledApkIdentity(shell,'tv.danmaku.bili'),Error,mode);
  assert.ok(calls.every(args=>['am','dumpsys','pm','stat','sha256sum'].includes(args[0]!)));
 }
});

test('imported Android receipt, caller binding and staged bytes cannot be substituted even at the same version',async()=>{
 const f=await importedBuildFixture();try{
  assert.equal(f.build.versionCode,f.other.versionCode);assert.notEqual(f.selected.buildBinding!.binary.sha256,f.candidate.buildBinding!.binary.sha256);
  await assert.rejects(resolveBuildSelection(f.store,f.project,f.build.id,f.candidate.buildBinding),/binding is missing or changed/);
  await assert.rejects(resolveBuildSelection(f.store,{...f.project,id:'foreign'},f.build.id),/receipt project/);
  await f.store.put('app-builds',f.build.id,{...f.build,versionName:'forged'});await assert.rejects(resolveBuildSelection(f.store,f.project,f.build.id),/manifest differs/);
  await f.store.put('app-builds',f.build.id,f.build);await writeFile(f.build.path,'changed bytes, same manifest from fake aapt2');await assert.rejects(resolveBuildSelection(f.store,f.project,f.build.id),/内容与导入回执/);
 }finally{await f.close();}
});

test('Simulator imported receipt freezes the whole staged bundle while installed admission proves only executable bytes',{skip:process.platform!=='darwin'},async()=>{
 const f=await importedBuildFixture();try{
  const project=ProjectSchema.parse({id:'ios',name:'Synthetic Simulator',platform:'ios',appId:simulatorManifest.CFBundleIdentifier});await f.store.put('projects',project.id,project);
  const root=path.join(f.root,'ios');await mkdir(root);const bundle=await simulatorBundle(root),build=await importAppBuild(f.store,project.id,bundle),selected=await resolveBuildSelection(f.store,project,build.id);
  const ios:Device={...device,id:'synthetic-simulator',platform:'ios'},actual={appId:project.appId,platform:'ios',versionCode:build.versionCode,versionName:build.versionName,source:'ios-simctl-installed-bundle',executableSha256:selected.buildBinding!.binary.sha256};
  const {executableSha256,...missing}=actual;
  for(const identity of [missing,{...actual,executableSha256:'f'.repeat(64)},actual]){
   const calls:string[]=[],sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected,{device:ios,
    appIdentity:async(appId,options)=>{assert.equal(appId,project.appId);assert.equal(options?.strong,true);calls.push('identity');return identity;},
    recoverFileResources:async()=>{calls.push('recover');},startPreview:async()=>{calls.push('preview');return async()=>{};},
    startCapture:async()=>{calls.push('capture');return async()=>[];},launch:async()=>{calls.push('launch');},close:async()=>{calls.push('close');},
    observe:async()=>{calls.push('observe');return{id:id('obs'),deviceId:ios.id,at:new Date().toISOString(),appId:project.appId,width:10,height:10,tree:'',elements:[]};}}));
   try{
    if(identity!==actual){
     let runId='';await assert.rejects(sessions.create(project,ios,[],undefined,undefined,false,true,selected),error=>{runId=(error as any).runId;return /executable SHA256/.test(String(error))&&Boolean(runId);});
     assert.deepEqual(calls,['identity']);assert.equal(sessions.has(runId),false);
     const run=await f.store.get<any>('runs',runId),contract=await f.store.get<any>('runs/'+runId,'contract'),admission=await f.store.get<any>('build-admissions',runId);
     assert.equal(run.status,'blocked');assert.equal(contract.buildAdmission.accepted,false);assert.equal(admission.accepted,false);
     assert.deepEqual(contract.intendedAppIdentity,selected.buildBinding);assert.deepEqual(contract.appIdentity,identity);assert.deepEqual(admission.appIdentity,identity);sameBuildSelection(admission,selected);
     await assertRunBuild(f.store,selected,run,contract,true);const lock=new DeviceLock();await lock.acquire(f.store,ios.id);await lock.release();
    }else{
     const created=await sessions.create(project,ios,[],undefined,undefined,false,true,selected),contract=await f.store.get<any>('runs/'+created.run.id,'contract');
     assert.deepEqual(calls,['identity','recover','preview','observe']);assert.equal(contract.buildAdmission.accepted,true);assert.match(contract.buildAdmission.proofScope,/not whole-bundle resource proof/);
     await assertRunBuild(f.store,selected,created.run,contract);await sessions.cancel(created.run.id);assert.equal(calls.at(-1),'close');
    }
   }finally{await sessions.close();}
  }
  await f.store.put('app-builds',build.id,{...build,versionCode:'999'});await assert.rejects(resolveBuildSelection(f.store,project,build.id),/manifest differs/);await f.store.put('app-builds',build.id,build);
  await writeFile(path.join(build.path,'resource.txt'),'bundle resource tampering');await assert.rejects(resolveBuildSelection(f.store,project,build.id),/内容与导入回执/);await rm(path.join(build.path,'resource.txt'));
  await writeFile(path.join(build.path,'Fixture'),'executable tampering');await assert.rejects(resolveBuildSelection(f.store,project,build.id),/内容与导入回执/);
 }finally{await f.close();}
});

test('selected session rejects missing or same-version wrong byte proof before resource acquisition and releases only its lease',async()=>{
 const f=await importedBuildFixture();try{
  for(const identity of [{versionCode:'42',versionName:'1.2'},installedAndroid(f.candidate),{...installedAndroid(f.selected),appId:'foreign.app'},{...installedAndroid(f.selected),platform:'ios'},{...installedAndroid(f.selected),versionCode:'43'}]){
   const calls:string[]=[];const sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected,{appIdentity:async(_id,options)=>{assert.equal(options?.strong,true);calls.push('identity');return identity;},recoverFileResources:async()=>{calls.push('recover');},startPreview:async()=>{calls.push('preview');return async()=>{};},startCapture:async()=>{calls.push('capture');return async()=>[];},launch:async()=>{calls.push('launch');},act:async()=>{calls.push('act');},close:async()=>{calls.push('close');},observe:async()=>{calls.push('observe');throw Error('Must not observe rejected build');}}));
   let runId='';try{await assert.rejects(sessions.create(f.project,device,[],undefined,undefined,false,true,f.selected),error=>{runId=(error as any).runId;return Boolean(runId);});assert.deepEqual(calls,['identity']);assert.equal(sessions.has(runId),false);
    const run=await f.store.get<any>('runs',runId),contract=await f.store.get<any>('runs/'+runId,'contract');assert.equal(run.status,'blocked');assert.equal(contract.buildAdmission.accepted,false);await assertRunBuild(f.store,f.selected,run,contract,true);
    const lock=new DeviceLock();await lock.acquire(f.store,device.id);await lock.release();
   }finally{await sessions.close();}
  }
 }finally{await f.close();}
});

test('accepted debug observation failure closes optional-method-free drivers and retains failed cleanup ownership until retry',async()=>{
 const f=await importedBuildFixture();let fail=true,observations=0,closes=0;const sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected,{observe:async()=>{observations++;throw Error('Synthetic observe acquired then failed');},close:async()=>{closes++;if(fail)throw Error('Synthetic retained native resource');}}));
 try{let runId='';await assert.rejects(sessions.create(f.project,device,[],undefined,undefined,false,true,f.selected),error=>{runId=(error as any).runId;return Boolean(runId);});assert.equal(observations,1);assert.equal(closes,1);assert.equal(sessions.has(runId),true);assert.equal(sessions.get(runId).run.cleanup?.status,'failed');
  const lock=new DeviceLock();await assert.rejects(lock.acquire(f.store,device.id),/owned/);fail=false;const recovered=await sessions.finish(runId);assert.equal(recovered.cleanup?.status,'complete');assert.equal(closes,2);assert.equal(observations,1);await lock.acquire(f.store,device.id);await lock.release();
 }finally{fail=false;await sessions.close();await f.close();}
});

test('recovery rechecks selected installed bytes both before and after reconnect and never replays uncertain actions',async()=>{
 const f=await importedBuildFixture();let actual=f.selected,reconnections=0,actions=0,reads=0,changeAfterReconnect=false;
 const sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected,{appIdentity:async()=>{reads++;return installedAndroid(actual);},reconnect:async()=>{reconnections++;if(changeAfterReconnect)actual=f.candidate;},act:async()=>{actions++;throw Error('Synthetic uncertain action');}}));
 try{const created=await sessions.create(f.project,device,[],undefined,undefined,false,false,f.selected);await assert.rejects(sessions.act(created.run.id,{type:'wait',milliseconds:0}),/uncertain/);
  actual=f.candidate;await assert.rejects(sessions.recover(created.run.id),/SHA256/);assert.equal(reconnections,0);assert.equal(actions,1);
  actual=f.selected;changeAfterReconnect=true;await assert.rejects(sessions.recover(created.run.id),/SHA256/);assert.equal(reconnections,1);assert.equal(actions,1);
  actual=f.selected;changeAfterReconnect=false;assert.equal((await sessions.recover(created.run.id)).needsPostconditionCheck,true);assert.equal(reconnections,2);assert.equal(actions,1);assert.ok(reads>=6);
 }finally{await sessions.close();await f.close();}
});

test('actual external work propagates the immutable selection through mission, prepared task and task-scoped session',async()=>{
 const f=await importedBuildFixture(),service=new Service(f.store);await service.init();let workers=0;(service.host as any).options.spawn=()=>{workers++;throw Error('Managed worker forbidden');};(service.sessions as any).makeDriver=()=>fakeDriver(f.selected);
 try{const work=await service.call('work.create',{projectId:f.project.id,buildId:f.build.id,executionMode:'external',goal:'Inspect synthetic ready label',captureNetwork:false,planOnly:true,authorizeTaskTools:true});const mission=await f.store.get<any>('missions',work.entries[0].id);
  const rows=await until(()=>f.store.list<any>('tasks'),rows=>rows.some(t=>t.toolsAuthorizedAt)),analyze=rows[0]!;sameBuildSelection(work,f.selected);sameBuildSelection(mission,f.selected);sameBuildSelection(await taskBuildSelection(f.store,analyze),f.selected);assert.equal(analyze.status,'pending');assert.equal(work.error,undefined);assert.equal(workers,0);
  const task=await service.call('host.prepare',{projectId:f.project.id,missionId:mission.id,kind:'discover',executionMode:'external',device,captureNetwork:false});await service.call('host.start',{taskId:task.id,authorizeTaskTools:true});const claim=await service.call('host.claim',{taskId:task.id,executor:'Synthetic existing host'}),scope={_taskId:task.id,_taskClaimToken:claim.taskClaimToken};
  await assert.rejects(service.call('session.start',{...scope,projectId:f.project.id,device,buildId:f.other.id}),/overridden|binding/);
  const created=await service.call('session.start',{...scope,projectId:f.project.id,device});sameBuildSelection(created.run,f.selected);const saved=await f.store.get<any>('tasks',task.id);assert.deepEqual(saved.ownedRunIds,[created.run.id]);await assertRunBuild(f.store,f.selected,created.run,await f.store.get('runs/'+created.run.id,'contract'));await service.call('session.cancel',{...scope,runId:created.run.id});
  await f.store.put('tasks',task.id,{...saved,buildId:undefined,buildBinding:undefined});await assert.rejects(taskBuildSelection(f.store,await f.store.get('tasks',task.id)),/binding is missing or changed/);await f.store.put('tasks',task.id,saved);
 }finally{await service.close();assert.equal(workers,0);await f.close();}
});

test('Missions.executePlan preserves the frozen owner selection and external mode before handing off to a fake child',async()=>{
 const f=await importedBuildFixture();try{
  await f.store.put('sources','plan-source',{name:'Original plan source',hash:'plan-hash',topics:[],images:{}});
  const suite=SuiteSchema.parse({id:'plan-suite',projectId:f.project.id,title:'Original plan',sourceName:'Original plan source',sourceHash:'plan-hash',createdAt:'now',coverage:[],cases:[{id:'case',title:'Ready',goal:'ready',sourceIds:[],steps:['Observe'],checks:[{id:'ready',kind:'ui_text',description:'Ready label',expected:'ready'}]}]});await f.store.put('suites',suite.id,suite);
  await f.store.put('analyses','plan-analysis',{id:'plan-analysis',projectId:f.project.id,questions:[]});
  const original:Mission={...f.selected,id:'planned-owner',projectId:f.project.id,sourceId:'plan-source',workId:'plan-work',request:'Original fixed request',createdAt:'now',ownerPid:process.pid,executionMode:'external',status:'planned',stage:'report',fullSourcePlan:true,analysisId:'plan-analysis',suiteId:suite.id,autoData:false,captureNetwork:false,allowAccountActions:false,maxCases:1,taskIds:[],discoveryRunIds:[],runIds:[],scenarioIds:[],verdict:'inconclusive',gaps:['Original gap'],timeline:[]};
  await freezeBuildSelection(f.store,original.id,f.selected);await f.store.put('missions',original.id,original);
  const forbidden=async()=>{throw Error('No executor, preflight or device discovery in executePlan handoff test');},children:Parameters<Missions['start']>[0][]=[];
  const missions=new Missions(f.store,{prepare:forbidden,start:forbidden,wait:forbidden,cancel:forbidden,devices:forbidden});
  // Keep executePlan real; replace only its child boundary, not the business pipeline.
  missions.start=async input=>{children.push(input);return{...original,...input,id:'fake-plan-child',status:'running'};};
  const options={captureNetwork:false,autoData:false,allowAccountActions:false};
  await f.store.put('missions',original.id,{...original,...f.candidate});await assert.rejects(missions.executePlan(original.id,device,options),/binding is missing or changed/);
  assert.equal(children.length,0);assert.deepEqual(await f.store.keys('missions'),[original.id]);assert.deepEqual(await f.store.get('suites',suite.id),suite);
  await f.store.put('missions',original.id,original);await assert.rejects(missions.executePlan(original.id,device,{...options,executionMode:'managed'}),/cannot change/);assert.equal(children.length,0);
  const child=await missions.executePlan(original.id,device,options);assert.equal(children.length,1);sameBuildSelection(children[0]!,f.selected);sameBuildSelection(child,f.selected);
  assert.equal(children[0]!.executionMode,'external');assert.equal(children[0]!.parentMissionId,original.id);assert.equal(children[0]!.suiteId,suite.id);assert.equal(children[0]!.workId,original.workId);assert.equal(children[0]!.request,original.request);
  assert.deepEqual(await f.store.get('missions',original.id),original);assert.deepEqual(await f.store.get('suites',suite.id),suite);
 }finally{await f.close();}
});

async function referenceFixture(f:Awaited<ReturnType<typeof importedBuildFixture>>){
 await f.store.put('sources','source',{name:'Synthetic source',hash:'source-hash',topics:[{id:'request',text:'ready',path:[]}],images:{}});
 const suite=SuiteSchema.parse({id:'suite',projectId:f.project.id,title:'Synthetic readiness',sourceName:'Synthetic source',sourceHash:'source-hash',createdAt:'now',coverage:[{sourceId:'request',disposition:'covered',reason:'Explicit fixture',caseIds:['case']}],cases:[{id:'case',title:'Ready',goal:'ready',sourceIds:['request'],steps:['Observe readiness'],checks:[{id:'ready',kind:'ui_text',description:'ready',expected:'ready',sourceIds:['request'],phase:'after_step',stepIndex:0}]}]});await f.store.put('suites',suite.id,suite);
 const pkg=await freezeExecution(f.store,f.project,'source',suite,[],false,false),sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected));
 const created=await sessions.create(f.project,device,suite.cases[0]!.checks,{suiteId:suite.id,testCase:suite.cases[0]!},undefined,false,false,{...f.selected,executionMode:'external'});await sessions.batch(created.run.id,[{type:'observe',screenshot:false},{type:'check',checkId:'ready'}]);const run=await sessions.finish(created.run.id);assert.equal(run.verdict,'passed');
 const task={...f.selected,id:'reference-task',projectId:f.project.id,target:{appId:f.project.appId,platform:'android'},device,executionMode:'external',kind:'run',executionPackageId:pkg.id,ownedRunIds:[run.id]};await freezeBuildSelection(f.store,task.id,f.selected);await f.store.put('tasks',task.id,task);
 const mission={...f.selected,id:'reference',projectId:f.project.id,sourceId:'source',executionSuiteId:suite.id,suiteId:suite.id,executionPackageId:pkg.id,executionMode:'external',device,status:'completed',request:'ready',gaps:[],runIds:[run.id],discoveryRunIds:[],taskIds:[task.id],timeline:[]};await freezeBuildSelection(f.store,mission.id,f.selected);await f.store.put('missions',mission.id,mission);
 return{sessions,suite,pkg,run,task,mission,replay:await recordReplay(f.store,run.id)};
}

test('verified replay selects candidate bytes separately and explicit empty candidate never inherits the reference selection',async()=>{
 const f=await importedBuildFixture(),r=await referenceFixture(f);let actual=f.selected;
 const sessions=new HostSessions(f.store,undefined,()=>fakeDriver(actual));try{
  for(const selected of [f.candidate,{}]){actual=f.candidate;const run=await runReplay(f.store,sessions,r.replay.id,device,false,undefined,{executionMode:'external',candidateSelection:selected});sameBuildSelection(run as typeof run&BuildSelection,selected);assert.equal(run.verdict,'passed');const contract=await f.store.get<any>('runs/'+run.id,'contract');sameBuildSelection(contract,selected);if(!selected.buildId)assert.equal(contract.buildAdmission,undefined);else assert.equal(contract.appIdentity.apkSha256,f.candidate.buildBinding!.binary.sha256);}
  actual=f.selected;const preserved=await runReplay(f.store,sessions,r.replay.id,device);sameBuildSelection(preserved as typeof preserved&BuildSelection,f.selected);
 }finally{await sessions.close();await r.sessions.close();await f.close();}
});

test('replacement between selected cases blocks the second case before capture or launch, preserving first-case evidence',async()=>{
 const f=await importedBuildFixture(),r=await referenceFixture(f);let captures=0,launches=0,closes=0;
 (r.sessions as any).makeDriver=()=>fakeDriver(f.candidate,{startCapture:async()=>{captures++;return async()=>[];},launch:async()=>{launches++;},close:async()=>{closes++;}});
 try{let rejected='';await assert.rejects(r.sessions.create(f.project,device,r.suite.cases[0]!.checks,{suiteId:r.suite.id,testCase:{...r.suite.cases[0]!,id:'second-case'}},undefined,false,false,f.selected),error=>{rejected=(error as any).runId;return Boolean(rejected);});assert.equal(captures,0);assert.equal(launches,0);assert.equal(closes,0);assert.equal((await f.store.get<any>('runs',r.run.id)).verdict,'passed');const second=await f.store.get<any>('runs',rejected);assert.equal(second.status,'blocked');assert.equal(second.verdict,'blocked');assert.deepEqual(second.results,[]);}
 finally{await r.sessions.close();await f.close();}
});

test('task result and replay recording reject self-hashed forged bindings or admission evidence',async()=>{
 const f=await importedBuildFixture(),r=await referenceFixture(f),contract=await f.store.get<any>('runs/'+r.run.id,'contract');try{
  assert.equal(await completedTaskVerdict(f.store,r.task,r.suite,[],[r.run]),'passed');
  for(const changed of [{...contract,...f.candidate},{...contract,appIdentity:installedAndroid(f.candidate)},{...contract,buildAdmission:{...contract.buildAdmission,accepted:false}}]){
   const forged={...r.run,contractHash:digest(changed)};await f.store.put('runs',r.run.id,forged);await f.store.put('runs/'+r.run.id,'contract',changed);await assert.rejects(completedTaskVerdict(f.store,r.task,r.suite,[],[forged]));await assert.rejects(recordReplay(f.store,r.run.id));
  }
  await f.store.put('runs',r.run.id,r.run);await f.store.put('runs/'+r.run.id,'contract',contract);
  await f.store.put('tasks',r.task.id,{...r.task,...f.candidate});await assert.rejects(recordReplay(f.store,r.run.id),/binding is missing or changed/);
 }finally{await r.sessions.close();await f.close();}
});

test('unstarted fast candidate fallback receives explicit unselected build and never carries reference binding',async()=>{
 const f=await importedBuildFixture(),r=await referenceFixture(f);await seedVersionWork(f.store,'work',f.project.id,f.selected,{});let handoffs=0;
 const sessions=new HostSessions(f.store,undefined,()=>fakeDriver(f.selected));sessions.batch=async()=>({status:'paused',completedSteps:0,reason:'Synthetic initial target absent',failure:{code:'TARGET_NOT_READY',dispatched:false}} as any);
 const missions={replay:async(_id:string,_device:Device,options:any)=>{handoffs++;assert.equal(options.buildId,null);const {buildId,buildBinding,...old}=r.mission,child={...old,id:'fallback',runIds:[],status:'completed'};await freezeBuildSelection(f.store,child.id,{});await f.store.put('missions',child.id,child);return child;},wait:async()=>{},cancel:async()=>{}};
 const versions=new VersionRuns(f.store,missions as any,sessions);try{const started=await versions.start({workId:'work',referenceMissionId:r.mission.id,devices:[device]});await versions.wait(started.id);const result=await f.store.get<any>('version-runs',started.id);assert.equal(handoffs,1);assert.equal(result.missionIds.length,2);assert.notEqual(result.verdict,'passed');for(const key of result.missionIds)sameBuildSelection(await f.store.get<any>('missions',key),{});}
 finally{await versions.close();await sessions.close();await r.sessions.close();await f.close();}
});

test('fallible child build validation cannot escape VersionRuns cancellation and cleanup drain',async()=>{
 const f=await importedBuildFixture(),r=await referenceFixture(f);await seedVersionWork(f.store,'work',f.project.id,f.selected,{});const entered=gate(),cleanup=gate();let cancelled=0;
 const missions={replay:async()=>{const child={...r.mission,id:'invalid-child',status:'running',runIds:[]};await f.store.put('missions',child.id,child);return child;},cancel:async(key:string)=>{assert.equal(key,'invalid-child');cancelled++;entered.release();await cleanup.promise;await f.store.put('missions',key,{...await f.store.get<any>('missions',key),status:'cancelled'});},wait:async()=>{throw Error('Invalid child must be cancelled before wait');}};
 const versions=new VersionRuns(f.store,missions as any);try{const started=await versions.start({workId:'work',referenceMissionId:r.mission.id,devices:[device]});await entered.promise;let settled=false;const waiting=versions.wait(started.id).then(()=>settled=true);await new Promise(r=>setImmediate(r));assert.equal(settled,false);assert.deepEqual((await f.store.get<any>('version-runs',started.id)).missionIds,['invalid-child']);cleanup.release();await waiting;assert.equal(cancelled,1);assert.equal((await f.store.get<any>('missions','invalid-child')).status,'cancelled');assert.equal((await f.store.get<any>('version-runs',started.id)).status,'blocked');}
 finally{cleanup.release();await versions.close();await r.sessions.close();await f.close();}
});

test('interrupted external mission merges authoritative selected task ownership and preserves known failed evidence',async()=>{
 const f=await importedBuildFixture();try{
  const mission={...f.selected,id:'interrupted',projectId:f.project.id,executionMode:'external',status:'running',verdict:'inconclusive',taskIds:[],activeTaskId:'interrupted-task',runIds:[],discoveryRunIds:[]};await freezeBuildSelection(f.store,mission.id,f.selected);await f.store.put('missions',mission.id,mission);
  await freezeBuildSelection(f.store,'interrupted-task',f.selected);await f.store.put('tasks','interrupted-task',{...f.selected,id:'interrupted-task',missionId:mission.id,projectId:f.project.id,kind:'discover',executionMode:'external',status:'running',externalOwnerId:'dead-owner',externalClaim:{status:'claimed',tokenHash:'a'.repeat(64)},ownedRunIds:['interrupted-run'],verdict:'failed'});
  await f.store.put('runs','interrupted-run',{...f.selected,id:'interrupted-run',projectId:f.project.id,status:'blocked',verdict:'failed',results:[],cleanup:{status:'failed',reason:'Retained synthetic resource'}});
  const work={...f.selected,id:'interrupted-work',projectId:f.project.id,kind:'verify',title:'Interrupted selected work',goal:'ready',executionMode:'external',control:'automatic',device,sourceIds:[],sampleIds:[],seedScenarioIds:[],entries:[{kind:'mission',id:mission.id}],events:[]};await freezeBuildSelection(f.store,work.id,f.selected);await freezeBuildSelection(f.store,work.id+'_candidate',{});await f.store.put('test-works',work.id,work);
  const service=new Service(f.store);try{await service.init();const saved=await f.store.get<any>('missions',mission.id),task=await f.store.get<any>('tasks','interrupted-task');assert.equal(saved.status,'blocked');assert.equal(saved.verdict,'failed');assert.deepEqual(saved.discoveryRunIds,['interrupted-run']);assert.equal(saved.activeTaskId,undefined);sameBuildSelection(saved,f.selected);assert.equal(task.externalClaim.status,'revoked');assert.equal(task.status,'blocked');await assert.rejects(service.call('host.claim',{taskId:task.id,executor:'No reassignment'}));assert.equal((await f.store.get<any>('runs','interrupted-run')).cleanup.status,'failed');const next=await service.call('work.create',{projectId:f.project.id,goal:'Cannot hide failed cleanup',device,executionMode:'external',captureNetwork:false,planOnly:true,authorizeTaskTools:true});assert.equal(next.status,'paused');assert.equal(next.entries.length,0);assert.match(next.error,/清理|资源|设备/);}
  finally{await service.close();}
 }finally{await f.close();}
});

test('actual server close failure retains file ownership until authenticated HTTP ACK, cleanup, release and cancel retry',async()=>{
 const f=await importedBuildFixture(),app=await startServer(f.store.root),scope={deviceId:device.id,appId:f.project.appId,platform:'android' as const};
 const binding={...scope,containerIdentity:'501:1:2',helperSha256:'a'.repeat(64),resourceId:'files_'+'b'.repeat(32),nativeOwner:'owned_fixture',uid:501},ledger=new AppFilePushLedger(scope,path.join(f.root,'ledger')),resource=path.join(f.root,'retained-files');
 const request={transferId:'transfer_'+'c'.repeat(32),operation:'push' as const,sourceId:'source_'+'d'.repeat(32),path:'cache/unknown.bin',bytes:'0',sha256:digest('fixture'),mode:'create' as const,publication:'atomic' as const,timeoutMs:1000};
 let prepared=false,nativeOwner=false,closes=0,observations=0,pushes=0,prepares=0,actions=0,launches=0,driverCreations=0,runId='';const lifecycle:string[]=[];
 (app.service.sessions as any).makeDriver=()=>{driverCreations++;return fakeDriver(f.selected,{
  prepareFiles:async appId=>{assert.equal(appId,scope.appId);prepares++;await mkdir(resource);prepared=true;return{protocol:1,appId,deviceId:device.id,source:'android-run-as',preparationId:binding.resourceId,containerIdentity:binding.containerIdentity,helperSha256:binding.helperSha256,temporaryDirectory:'vela-files-fixture',prepared:true,warnings:['Synthetic retained-file fixture only']};},
  pushFile:async(appId,input)=>{assert.equal(appId,scope.appId);assert.equal(prepared,true);assert.deepEqual(input,request);const begun=await ledger.begin(input,binding,'501:1:3');assert.equal(begun.created,true);if(!begun.created)throw Error('Upload must not be replayed');pushes++;nativeOwner=true;for(const name of ['native-owner','journal','part'])await writeFile(path.join(resource,name),'owned synthetic artifact');return ledger.unknown(input.transferId,begun.ownerToken,'Synthetic native completion lost');},
  pendingFilePushes:async()=>ledger.pending(),filePushOutcome:async(_appId,key)=>ledger.outcome(key),
  acknowledgeFilePush:async(appId,key,accept)=>{assert.equal(appId,scope.appId);assert.equal(key,request.transferId);const outcome=await ledger.acknowledge(key,accept,async owner=>{assert.deepEqual(owner,binding);await rm(path.join(resource,'native-owner'));nativeOwner=false;});lifecycle.push('ack');return outcome;},
  cleanupFilePush:async(_appId,key)=>{const outcome=await ledger.outcome(key);assert.ok(outcome?.acknowledgedAt);assert.equal(nativeOwner,false);for(const name of ['journal','part'])await rm(path.join(resource,name));const removed=await ledger.artifactsRemoved(key,outcome);lifecycle.push('cleanup');return removed;},
  releaseFiles:async appId=>{assert.equal(appId,scope.appId);const outcome=await ledger.outcome(request.transferId);assert.ok(outcome?.artifactsRemovedAt);assert.equal(nativeOwner,false);await rm(resource,{recursive:true});prepared=false;lifecycle.push('release');return{protocol:1,appId,deviceId:device.id,source:'android-run-as',preparationIds:[binding.resourceId],released:true};},
  close:async()=>{closes++;const outcome=await ledger.outcome(request.transferId);if(prepared||nativeOwner||outcome&&(!outcome.acknowledgedAt||!outcome.artifactsRemovedAt))throw Error('Retained file resource requires original ACK, artifact cleanup and release');
   // Model a native helper draining after release; no external failure/release switch.
   if(outcome)await new Promise(r=>setTimeout(r,250));lifecycle.push('close');},
  launch:async()=>{launches++;},act:async()=>{actions++;},observe:async()=>{observations++;return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:f.project.appId,width:10,height:10,tree:'',elements:[]};}});};
 const call=async(method:string,input:any={},token=app.token)=>{const response=await fetch(app.url+'/api/call',{method:'POST',headers:{authorization:'Bearer '+token,'content-type':'application/json'},body:JSON.stringify({method,input})});return{status:response.status,body:await response.json() as any};};
 const ok=async(method:string,input:any={})=>{const response=await call(method,input);assert.equal(response.status,200,JSON.stringify(response.body));return response.body;};
 const idle=()=>until(async()=>app.service.sessions.has(runId)?app.service.sessions.get(runId):undefined,s=>!s||!s.busy&&!s.finalizing);
 try{
  const task=await ok('host.prepare',{projectId:f.project.id,buildId:f.build.id,kind:'discover',executionMode:'external',device});await ok('host.start',{taskId:task.id,authorizeTaskTools:true});
  const claim=await ok('host.claim',{taskId:task.id,executor:'Synthetic retained-file owner'}),taskScope={_taskId:task.id,_taskClaimToken:claim.taskClaimToken};
  const created=await ok('session.start',{...taskScope,projectId:f.project.id,device});runId=created.run.id;await ok('session.files.prepare',{...taskScope,runId});const unknown=await ok('session.files.push',{...taskScope,runId,request});assert.equal(unknown.state,'unknown');
  await assert.rejects(app.close(),/retained|incomplete|retry/i);assert.equal(app.server.listening,true);assert.equal(app.service.sessions.has(runId),true);const retained=app.service.sessions.get(runId);assert.equal(retained.cleanupOnly,true);assert.ok(retained.cancelReason);assert.equal(retained.run.cleanup?.status,'failed');
  const contender=new Store(f.store.root);await contender.init();await assert.rejects(acquireServiceLease(contender),/已有 MTest 服务/);const lock=new DeviceLock();await assert.rejects(lock.acquire(f.store,device.id),/owned/);
  const before={observations,actions,pushes,prepares,launches,driverCreations},ackInput={runId,transferId:request.transferId,acceptUnknown:true};
  assert.equal((await call('session.files.push.ack',ackInput,'wrong')).status,401);assert.equal((await ledger.outcome(request.transferId))!.acknowledgedAt,undefined);
  const stale=await call('session.files.push.pending',{...taskScope,runId});assert.equal(stale.status,400);assert.match(stale.body.error,/claims remain revoked/);
  for(const [method,input] of [['host.claim',{taskId:task.id,executor:'No new claim'}],['host.prepare',{projectId:f.project.id,kind:'discover',device}],['session.start',{projectId:f.project.id,device}],['session.files.prepare',{runId}],['session.act',{runId,action:{type:'wait',milliseconds:0}}],['session.files.push',{runId,request}],['session.recover',{runId}]] as const){const denied=await call(method,input);assert.equal(denied.status,400,method);assert.match(denied.body.error,/shutdown/);}
  assert.equal((await ok('run.get',{runId})).run.cleanup.status,'failed');assert.deepEqual((await ok('session.files.push.pending',{runId})).outcomes,[unknown]);assert.deepEqual((await ok('session.files.push.outcome',{runId,transferId:request.transferId})).outcome,unknown);
  const retryBefore=closes;assert.equal((await call('run.cancel',{runId})).status,400);assert.ok(closes>retryBefore);assert.equal(app.service.sessions.has(runId),true);
  const acknowledged=await ok('session.files.push.ack',ackInput);assert.equal(acknowledged.state,'unknown');assert.equal(acknowledged.endedAt,unknown.endedAt);assert.ok(acknowledged.acknowledgedAt);await idle();assert.equal(app.service.sessions.has(runId),true);assert.equal(prepared,true);
  const cleaned=await ok('session.files.push.cleanup',{runId,transferId:request.transferId});assert.equal(cleaned.state,'unknown');assert.ok(cleaned.artifactsRemovedAt);await idle();assert.equal(app.service.sessions.has(runId),true);assert.equal(prepared,true);
  assert.deepEqual((await ok('session.files.push.pending',{runId})).outcomes,[]);assert.deepEqual((await ok('session.files.push.outcome',{runId,transferId:request.transferId})).outcome,cleaned);
  assert.equal((await ok('session.files.release',{runId})).released,true);const settled=await ok('run.cancel',{runId});assert.equal(settled.cleanup.status,'complete');assert.equal(app.service.sessions.has(runId),false);
  assert.deepEqual(lifecycle,['ack','cleanup','release','close']);assert.deepEqual({observations,actions,pushes,prepares,launches,driverCreations},before);assert.equal(pushes,1);await lock.acquire(f.store,device.id);await lock.release();
  await app.close();assert.equal(app.server.listening,false);const next=await startServer(f.store.root);await next.close();
 }finally{
  // Failure cleanup uses the same authenticated recovery routes, never a resource toggle.
  if(runId&&app.service.sessions.has(runId)){await idle();for(const [method,input] of [['session.files.push.ack',{runId,transferId:request.transferId,acceptUnknown:true}],['session.files.push.cleanup',{runId,transferId:request.transferId}],['session.files.release',{runId}]] as const){await call(method,input).catch(()=>{});await idle();}}
  await app.close();await f.close();
 }
});
