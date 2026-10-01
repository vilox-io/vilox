import assert from 'node:assert/strict';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash} from 'node:crypto';
import {HostSessions} from '../dist/sessions.js';
import {Store} from '../dist/store.js';
import {ProjectSchema,DeviceSchema} from '../dist/contracts.js';
import {adbPath,ActionRejectedError} from '../packages/device/dist/index.js';

const [phase,serial]=process.argv.slice(2);assert.ok(['baseline','verify','deadline-baseline','deadline-verify'].includes(phase));assert.match(serial??'',/^emulator-\d+$/);assert.equal(process.argv.length,4);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=path.resolve(root,'../work/vela-enterprise-goal/webview-guards',`${phase}-${Date.now()}`);await mkdir(output,{recursive:true,mode:0o700});
const exec=promisify(execFile),adb=await adbPath();
const runAdb=async args=>(await exec(adb,['-s',serial,...args],{timeout:30000,maxBuffer:8*1024*1024})).stdout.trim();
assert.equal(await runAdb(['shell','getprop','ro.kernel.qemu']),'1');assert.match(await runAdb(['emu','avd','name']),/^AndroidWorldAvd/);
const forwards=await runAdb(['forward','--list']),proxy=await runAdb(['shell','settings','get','global','http_proxy']);
const installed=(await runAdb(['shell','pm','path','dev.vela.demo'])).replace(/^package:/,'');assert.match(installed,/^\/data\/app\/.+\/base\.apk$/);
await runAdb(['pull',installed,path.join(output,'installed-demo.apk')]);
const hash=b=>createHash('sha256').update(b).digest('hex');assert.equal(hash(await readFile(path.join(output,'installed-demo.apk'))),hash(await readFile(path.join(root,'bin/vela-demo.apk'))));
const store=new Store(path.join(output,'home'));await store.init();const sessions=new HostSessions(store);
const project=ProjectSchema.parse({id:'webview-foundation',name:'WebView foundation fixture',platform:'android',appId:'dev.vela.demo',maxActions:100,timeoutSeconds:180});
const device=DeviceSchema.parse({id:serial,name:'AndroidWorldAvd',platform:'android',kind:'simulator',status:'device'});
const report={phase,device:serial,scope:'Actual Android Driver + shared HostSessions WebView path. Independent Demo fixture; no Bilibili business, SDK/CLI parity, network/CA or physical-device acceptance claim.',checks:[],contradictions:[],runs:[],cleanupErrors:[],calls:[],passed:false};
let runId,target,error;
async function call(action){const start=performance.now();try{const result=await sessions.webview(runId,action);report.calls.push({action,result,wallMs:performance.now()-start});return result;}catch(error){report.calls.push({action,error:String(error),rejectedBeforeDispatch:error instanceof ActionRejectedError,wallMs:performance.now()-start});throw error;}}
async function inspect(rootPath){return call({type:'inspect',targetId:target.id,...(rootPath?{rootPath}:{})});}
function field(packet,id){const matches=packet.elements.filter(e=>e.id===id);assert.equal(matches.length,1,id+' unique');return matches[0];}
async function open(restart=true){
 const current=await sessions.create(project,device,[],undefined,undefined,restart);runId=current.run.id;report.runs.push(runId);
 if(restart){const menu=await sessions.observe(runId,false),buttons=menu.elements.filter(e=>e.text==='WEBVIEW 诊断面板'&&e.className==='android.widget.Button');assert.equal(buttons.length,1);
 await sessions.act(runId,{type:'tap',observationId:menu.id,elementId:buttons[0].id});}
 const deadline=Date.now()+15000;let targets,initial;
 do{targets=(await call({type:'list'})).targets;if(targets.length===1){target=targets[0];const packet=await inspect();if(packet.elements.some(e=>e.id==='result'&&e.text==='Vela Demo WebView')){initial=packet;target.url=packet.url;break;}}await new Promise(resolve=>setTimeout(resolve,100));}while(Date.now()<deadline);
 assert.equal(targets.length,1,'Demo exposes exactly one current App WebView');assert.ok(initial,'The expected fixture document must finish loading');assert.equal(field(initial,'result').text,'Vela Demo WebView');
}
async function close(){if(runId){const closed=await sessions.cancel(runId,'Controlled foundation fixture ended');assert.equal(closed.cleanup?.status,'complete');runId=undefined;}}
try{
 await open();
 if(phase.startsWith('deadline-')){
  const clockBefore=Date.now(),deviceBefore=Number(await runAdb(['shell','date','+%s%3N'])),clockAfter=Date.now();assert.ok(Number.isSafeInteger(deviceBefore));
  report.clockOffset={min:deviceBefore-clockAfter,max:deviceBefore-clockBefore};
  await call({type:'click',targetId:target.id,expectedUrl:target.url,selector:'#arm-delay'});assert.equal(field(await inspect(),'delay-state').text,'armed');
  let failed;try{await call({type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#late-input',text:'must not mutate after timeout'});}catch(e){failed=e;}
  assert.ok(failed&&!(failed instanceof ActionRejectedError),'Already sent mutation has an uncertain timeout');
  const oldRunId=runId;await close();const released=await store.get('runs',oldRunId);report.releasedAt=released.endedAt;
  await open(false);assert.equal(field(await inspect(),'delay-state').text,'armed','The successor reused the same document without restart');
  const observedUntil=Date.now()+6000;let observed;
  do{observed=await inspect();if(field(observed,'late-input').value)break;await new Promise(resolve=>setTimeout(resolve,100));}while(Date.now()<observedUntil);
  const endingClockBefore=Date.now(),deviceAfter=Number(await runAdb(['shell','date','+%s%3N'])),endingClockAfter=Date.now();
  const offsetMin=Math.max(report.clockOffset.min,deviceAfter-endingClockAfter),offsetMax=Math.min(report.clockOffset.max,deviceAfter-endingClockBefore);assert.ok(offsetMin<=offsetMax,'Device/host clock alignment changed across this fixture');
  assert.equal(field(observed,'delay-state').text,'fired','The delayed renderer callback must actually resume before acceptance');
  const echo=field(observed,'late-at').text,actual=field(observed,'late-input').value;
  report.deadlineEvidence={actual,echo,successorRunId:runId,clockOffset:{min:offsetMin,max:offsetMax}};
  if(phase==='deadline-baseline'){
   assert.equal(actual,'must not mutate after timeout');const at=Number(echo);assert.ok(Number.isSafeInteger(at));assert.ok(at-offsetMax>Date.parse(released.endedAt),'Old tool mutation actually occurred after device lease release');
   report.deadlineContradictionConfirmed=true;
  }else{assert.equal(actual,'');assert.equal(echo,'not-triggered');report.checks.push('expired renderer continuation cannot mutate after owner release');report.passed=true;}
 }else{
 const text='Vela 中文 🎯 & 42';
 await call({type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#name',text});assert.equal(field(await inspect(),'name').value,text);report.checks.push('current main-document Unicode value readback');
 for(const [id,classification] of [['focus-replace','unknown'],['focus-readonly','unknown'],['input-replace','unknown'],['checkbox-control','rejected']]){
  const action={type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#'+id,text};
  let result,failure;try{result=await call(action);}catch(e){failure=e;}
  const observed=field(await inspect(),id);
  if(phase==='baseline'){
   assert.equal(failure,undefined);assert.equal(result.dispatched,true);
   const contradicts=id==='checkbox-control'?observed.value===text:id==='focus-readonly'?field(await inspect(),'readonly-status').text==='readonly'&&observed.value===text:observed.value!==text;
   assert.equal(contradicts,true,id+' reproduces the successful-but-invalid result');report.contradictions.push({id,result,observed});
  }else{
   assert.ok(failure,id+' must not report a successful fill');assert.equal(failure instanceof ActionRejectedError,classification==='rejected');
   assert.equal(observed.value,id==='checkbox-control'?'original':'',id+' current target must retain its expected value');
   if(id==='focus-readonly')assert.equal(field(await inspect(),'readonly-status').text,'readonly');
   const events=await store.events(runId),receipt=events.filter(e=>e.type==='webview_error').at(-1);assert.equal(receipt.data.dispatched,classification==='rejected'?false:'unknown');
   if(classification==='unknown'){
    const before=(await store.events(runId)).filter(e=>e.type==='webview_intent').length;
    await assert.rejects(call({type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#name',text:'must not replay'}),/先恢复连接/);
    assert.equal((await store.events(runId)).filter(e=>e.type==='webview_intent').length,before,'uncertain fill forbids another mutation');
    await sessions.recover(runId);assert.equal(field(await inspect(),'name').value,text,'recovery did not replay a fill');
   }
   report.checks.push(id+' current-node guard and '+classification+' receipt');
  }
 }
 const invisible={type:'click',targetId:target.id,expectedUrl:target.url,selector:'#hidden-action'};
 if(phase==='baseline'){assert.equal((await call(invisible)).dispatched,true);assert.equal(field(await inspect(),'hidden-result').text,'hidden-clicked');report.contradictions.push({id:'hidden-action',observed:'hidden-clicked'});}
 else{assert.equal(field(await inspect(),'hidden-action').visible,false);await assert.rejects(call(invisible),ActionRejectedError);assert.equal(field(await inspect(),'hidden-result').text,'not-clicked');report.checks.push('transparent control cannot click or report visible');}
 await assert.rejects(call({type:'click',targetId:target.id,expectedUrl:target.url,selector:'.duplicate'}),ActionRejectedError);report.checks.push('ambiguous selector rejects before dispatch');
 if(phase==='verify'){
  for(const [selector,rootPath,expected] of [['#shadow-input',[{kind:'shadow',selector:'#shadow-host'}],'shadow value'],['#nested',[{kind:'frame',selector:'#frame',expectedUrl:'about:srcdoc'}],'frame value']]){
   await call({type:'fill',targetId:target.id,expectedUrl:target.url,selector,text:expected,rootPath});assert.equal(field(await inspect(rootPath),selector.slice(1)).value,expected);report.checks.push(selector+' owned root exact readback');
  }
  await call({type:'click',targetId:target.id,expectedUrl:target.url,selector:'#submit'});assert.equal(field(await inspect(),'result').text,'完成');report.checks.push('click remains effective on the current visible control');
  await sessions.observe(runId,true);report.passed=true;
 }else{assert.equal(report.contradictions.length,5);report.baselineContradictionsConfirmed=true;}
 }
}catch(e){error=e;report.error=String(e.stack??e);}
finally{
 try{await close();await sessions.close();report.closed=true;}catch(e){report.cleanupErrors.push(String(e));}
 try{assert.equal(await runAdb(['forward','--list']),forwards);assert.equal(await runAdb(['shell','settings','get','global','http_proxy']),proxy);report.routesUnchanged=true;}catch(e){report.cleanupErrors.push(String(e));}
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});
 console.log(JSON.stringify({output,phase,passed:report.passed,baselineContradictionsConfirmed:report.baselineContradictionsConfirmed,deadlineContradictionConfirmed:report.deadlineContradictionConfirmed,error:report.error,cleanupErrors:report.cleanupErrors}));
 if(error||report.cleanupErrors.length||phase.endsWith('verify')&&!report.passed)process.exitCode=1;
}
