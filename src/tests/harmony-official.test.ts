import test from 'node:test';
import assert from 'node:assert/strict';
import {driverFor,AndroidDriver,ActionRejectedError} from '../../packages/device/dist/index.js';
import {HarmonyDriver} from '../../packages/device/dist/harmony.js';
import {HarmonyCliControl} from '../../packages/device/dist/harmony-cli-control.js';
import {IosDriver} from '../../packages/device/dist/ios-wda.js';

test('each platform exposes one driver for physical devices and simulators',()=>{
  for(const [platform,Driver] of [['android',AndroidDriver],['ios',IosDriver],['harmony',HarmonyDriver]] as const){
    for(const kind of ['physical','simulator'] as const)
      assert.ok(driverFor({id:'fixture',name:'fixture',platform,kind,status:'device'}) instanceof Driver);
  }
});

test('Harmony phones and simulators use the same official CLI by default',()=>{
  const device={id:'fixture',name:'fixture',platform:'harmony' as const,status:'device' as const};
  const physical=driverFor({...device,kind:'physical'}),simulator=driverFor({...device,kind:'simulator'});
  assert.equal((physical as any).control.source,'harmony-uitest-cli');
  assert.equal((simulator as any).control.source,'harmony-uitest-cli');
});

test('Harmony CLI validates geometry and uses official input commands without a HAP',async()=>{
  const calls:string[][]=[];
  const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return args[1]==='--version'?'6.0.2.3':'No Error';},async()=>Buffer.from('{}'));
  await control.ready();
  await control.click('app.test',120,240,400,800);
  await control.swipe('app.test',120,600,120,200,500,400,800);
  await control.back('app.test');
  assert.deepEqual(calls,[
    ['uitest','--version'],
    ['uitest','uiInput','click','120','240'],
    ['uitest','uiInput','swipe','120','600','120','200','800'],
    ['uitest','uiInput','keyEvent','Back']
  ]);
  await assert.rejects(control.click('app.test',400,240,400,800),/outside/);
  await assert.rejects(control.longClick('app.test',120,240,700,400,800),/fixed 1500 ms/);
  assert.equal(calls.length,4);
});

test('Harmony empty-field input uses verified focus without clearing or a second coordinate click',async()=>{
 const calls:string[][]=[];let reads=0;
 const target={id:'e',packageName:'app.test',resourceId:'input',className:'TextInput',text:'',description:'',clickable:true,bounds:[10,10,110,60] as [number,number,number,number]};
 const raw={attributes:{bounds:'[0,0][400,800]'},children:[{attributes:{bundleName:'app.test',focused:'true'},children:[{attributes:{id:'input',type:'TextInput',text:'',focused:'true',enabled:'true',bounds:'[10,10][110,60]'}}]}]};
 const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return args[1]==='--version'?'6.0.2.3':'No Error';},async()=>{reads++;return Buffer.from(JSON.stringify(raw))});
 await control.inputText(target,60,35,'中文 🎯');
 assert.deepEqual(calls.filter(args=>args[1]==='uiInput'),[['uitest','uiInput','click','60','35'],['uitest','uiInput','text','中文 🎯']]);assert.equal(reads,1);
});

test('Harmony replacement requires native empty-value proof after clearing and never types after a failed guard',async()=>{
 for(const bad of ['none','missing-initial-value','changed-value','missing-cleared-value','not-cleared','moved','unfocused','duplicate']){
  const calls:string[][]=[];let reads=0;
  const target={id:'e',packageName:'app.test',resourceId:'input',className:'TextInput',text:'old',description:'',clickable:true,bounds:[10,10,110,60] as [number,number,number,number]};
  const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return args[1]==='--version'?'6.0.2.3':'No Error';},async()=>{
   reads++;const attrs:any={id:'input',type:'TextInput',text:reads===1?'old':'',focused:'true',enabled:'true',bounds:'[10,10][110,60]'};
   if(bad==='missing-initial-value'&&reads===1||bad==='missing-cleared-value'&&reads===2)delete attrs.text;
   if(bad==='changed-value'&&reads===1)attrs.text='changed';
   if(bad==='not-cleared'&&reads===2)attrs.text='old';
   if(bad==='moved'&&reads===2)attrs.bounds='[20,10][120,60]';
   if(bad==='unfocused'&&reads===2)attrs.focused='false';
   const nodes=[{attributes:attrs},...(bad==='duplicate'&&reads===2?[{attributes:{...attrs}}]:[])];
   return Buffer.from(JSON.stringify({attributes:{bounds:'[0,0][400,800]'},children:[{attributes:{bundleName:'app.test',focused:'true'},children:nodes}]}));
  });
  if(bad==='none')await control.inputText(target,60,35,'next');else await assert.rejects(control.inputText(target,60,35,'next'),error=>!(error instanceof ActionRejectedError)&&/no replay/.test(String(error)));
  assert.equal(calls.filter(args=>args[2]==='text').length,bad==='none'?1:0,bad);
  assert.equal(calls.filter(args=>args[2]==='inputText').length,0);
  const actions=calls.filter(args=>args[1]==='uiInput');
  if(bad==='missing-initial-value'||bad==='changed-value')assert.equal(actions.length,1,'native value guard must precede clearing');
  else assert.deepEqual(actions.slice(1,3),[['uitest','uiInput','keyEvent','2072','2017'],['uitest','uiInput','keyEvent','2055']]);
 }
});

test('Harmony chooses documented text commands before mutation and never retries a failed modern input',async()=>{
 for(const [version,command,failed] of [['5.1.1.0','inputText',false],['5.1.1.1','text',false],['6.0.2.3','text',true]] as const){
  const calls:string[][]=[],target={id:'e',packageName:'app.test',resourceId:'input',className:'TextInput',text:'',description:'',clickable:true,bounds:[10,10,110,60] as [number,number,number,number]};
  const raw={attributes:{bounds:'[0,0][400,800]'},children:[{attributes:{bundleName:'app.test',focused:'true'},children:[{attributes:{id:'input',type:'TextInput',text:'',focused:'true',enabled:'true',bounds:'[10,10][110,60]'}}]}]};
  const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return args[1]==='--version'?version:args[2]===command&&failed?'[Fail] fixture input outcome uncertain':'No Error';},async()=>Buffer.from(JSON.stringify(raw)));
  if(failed)await assert.rejects(control.inputText(target,60,35,'value'),/input failed/);else await control.inputText(target,60,35,'value');
  assert.deepEqual(calls.filter(args=>['text','inputText'].includes(args[2]!)),[command==='text'?['uitest','uiInput','text','value']:['uitest','uiInput','inputText','60','35','value']]);
 }
});

test('unknown Harmony UiTest version cannot clear or type',async()=>{
 const target={id:'e',packageName:'app.test',resourceId:'input',className:'TextInput',text:'old',description:'',clickable:true,bounds:[10,10,110,60] as [number,number,number,number]};
 for(const version of ['unknown-version','999999999999999999999.0.0.0']){
  const calls:string[][]=[];const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return version;},async()=>Buffer.from('{}'));
  await assert.rejects(control.inputText(target,60,35,'value'),/CLI is unavailable/);assert.deepEqual(calls,[['uitest','--version']]);
 }
});

test('Harmony preparation failure reaches host recovery and blocks repeated mutation until observation is reconciled',async()=>{
 const {HostSessions}=await import('../sessions.js'),{Store,id}=await import('../store.js'),{ProjectSchema}=await import('../contracts.js');
 const {mkdtemp,rm}=await import('node:fs/promises'),os=await import('node:os'),path=await import('node:path');
 const {harmonyTree}=await import('../../packages/device/dist/harmony.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-dispatch-')),store=new Store(root);await store.init();
 const device={id:id('harmony_fixture'),name:'fixture',platform:'harmony' as const,kind:'simulator' as const,status:'device'},calls:string[][]=[];let reads=0;
 const field={id:'input',type:'TextInput',text:'old',focused:'true',enabled:'true',visible:'true',editable:'true',bounds:'[10,10][110,60]'};
 const raw=(attrs:any)=>({attributes:{bounds:'[0,0][400,800]'},children:[{attributes:{bounds:'[0,0][400,800]',bundleName:'app.test',focused:'true'},children:[{attributes:attrs}]}]});
 const observation=()=>({...harmonyTree(raw(field)),id:id('obs'),deviceId:device.id,at:new Date().toISOString(),tree:'{}'});
 const control=new HarmonyCliControl('fixture',async(_serial,args)=>{calls.push(args);return args[1]==='--version'?'6.0.2.3':'No Error';},async()=>Buffer.from(JSON.stringify(raw(++reads===1?field:{...field,text:undefined}))));
 const harmony=new HarmonyDriver(device,()=>control);harmony.observe=async()=>observation();
 const driver={device,launch:async()=>{},observe:async()=>observation(),act:harmony.act.bind(harmony),startCapture:async()=>async()=>[],close:async()=>{}};
 const sessions=new HostSessions(store,undefined,()=>driver);let runId:string|undefined;
 try{
  const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',platform:'harmony',appId:'app.test'}),device);runId=created.run.id;
  const target=created.observation.elements.find(element=>element.resourceId==='input')!;
  const action={type:'fill' as const,observationId:created.observation.id,elementId:target.id,text:'next'};
  await assert.rejects(sessions.act(runId,action),/dispatched, no replay/);assert.equal(sessions.get(runId).recoveryRequired,true);
  const before=calls.length;await assert.rejects(sessions.act(runId,action),/上次动作结果不确定/);assert.equal(calls.length,before);
  const events=await store.events(runId);assert.ok(events.some(event=>event.type==='action_error'&&(event.data as any).dispatched==='unknown'));assert.equal(events.some(event=>event.type==='action_rejected'&&(event.data as any).error?.includes('did not prove empty')),false);
 }finally{if(runId&&sessions.has(runId))await sessions.cancel(runId);await sessions.close();await rm(root,{recursive:true,force:true});}
});
