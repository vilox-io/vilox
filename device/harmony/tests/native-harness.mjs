import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { after } from 'node:test';
const here=path.dirname(fileURLToPath(import.meta.url));
const require=createRequire(path.resolve(here,'../../../worker/package.json'));
const {build}=require('esbuild');
const directory=fs.mkdtempSync(path.join(os.tmpdir(),'vilox-session-source-'));
after(()=>fs.rmSync(directory,{recursive:true,force:true}));
const built=await build({stdin:{contents:`export {ExecutionSession,ExecutionStopped,ExecutionAdmissionFailure} from './ExecutionSession';
export {NativeRuntime} from './NativeRuntime'; export {NativeServer} from './NativeServer';
export {NativeExecutor} from './NativeExecutor'; export {parseNativeLayout} from './NativeLayout';
export {abilityLaunchCommand,abilityCommandCompletion} from './AbilityLaunch';
export {AbilityLifecycle} from './AbilityLifecycle';
export {nativeEditable} from './NativeSemantics'; export {visualGuardBounds} from './VisualGuard';
export {resolveNativeSelector,NativeSelectorUnavailable} from './NativeSelector';
export {ComponentChanges} from './ComponentChanges';
export {NativeObservationFailure,ObservationFailureCode,CaptureStage,nativeSDKCode} from './NativeReadError';`,resolveDir:path.resolve(here,'../entry/src/main/ets/native'),loader:'ts'},
 bundle:true,platform:'node',format:'esm',write:false,loader:{'.ets':'ts'},resolveExtensions:['.ets'],
 plugins:[{name:'official-sdk-boundary',setup(builder){
  builder.onResolve({filter:/^\.\/LocalRuntime$/},args=>({path:args.path,namespace:'phase'}));
  builder.onLoad({filter:/.*/,namespace:'phase'},()=>({loader:'js',contents:'export const LocalRuntime={record(){}};'}));
  builder.onResolve({filter:/^(@ohos\.|@kit\.)/},args=>({path:args.path,namespace:'sdk'}));
  builder.onLoad({filter:/.*/,namespace:'sdk'},args=>({loader:'js',contents:
   args.path==='@ohos.util'?'export default globalThis.harmonyUtil;':
   args.path==='@ohos.net.socket'?'export default {constructTCPSocketServerInstance:()=>globalThis.harmonyFixture.socketServer};':
   args.path==='@kit.TestKit'?'export const abilityDelegatorRegistry={getAbilityDelegator:()=>globalThis.harmonyFixture.delegator};':
   args.path==='@ohos.multimodalInput.keyCode'?'export default {KeyCode:{KEYCODE_HOME:1,KEYCODE_CTRL_LEFT:2072,KEYCODE_A:2017,KEYCODE_V:2038,KEYCODE_MOVE_END:2082,KEYCODE_DEL:2055,KEYCODE_ENTER:2054,KEYCODE_ESCAPE:2070,KEYCODE_TAB:2049}};':
   args.path==='@ohos.pasteboard'?'export default {MIMETYPE_TEXT_PLAIN:"text/plain",ShareOption:{LOCALDEVICE:1},createData:(mimeType,text)=>({mimeType,text,property:{shareOption:2},getProperty(){return{...this.property};},setProperty(value){this.property=value;}}),getSystemPasteboard:()=>({setData:data=>globalThis.harmonyFixture.writeClipboard(data.text,data.property.shareOption,data.mimeType)})};':
   args.path==='@ohos.systemDateTime'?'export default {TimeType:{STARTUP:0},getUptime:()=>globalThis.harmonyFixture.now()};':
   'export default {};'}));
 }}]});
globalThis.harmonyUtil={generateRandomUUID:()=>randomUUID().replaceAll('-',''),
 TextEncoder:class{encodeInto(text){return new TextEncoder().encode(text);}},
 TextDecoder:{create(){return{decodeWithStream:bytes=>new TextDecoder('utf-8',{fatal:true}).decode(bytes)};}},
 Base64Helper:class{encodeToStringSync(bytes){return Buffer.from(bytes).toString('base64');}}};
const file=path.join(directory,'native.mjs');fs.writeFileSync(file,built.outputFiles[0].text);
export const source=await import(pathToFileURL(file).href);
export const schema=fs.readFileSync(path.resolve(here,'../../../contracts/generated/native-schema.json'),'utf8');
export const app='dev.vilox.demo';
export function deferred(){let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return{promise,resolve,reject};}
export function abilityLifecycleDump(state){return 'User ID #100\n  current mission lists:{\n'+(state===undefined?'':
 '    Mission ID #157  mission name #[#'+app+':entry:'+state.abilityName+']  lockedState #0  mission affinity #[]\n'+
 '      AbilityRecord ID #'+state.recordId+'\n        app name ['+app+']\n        main name ['+state.abilityName+']\n'+
 '        bundle name ['+app+']\n        ability type [PAGE]\n        state #'+state.abilityState+'  start time ['+state.startTime+']\n'+
 '        app state #FOREGROUND\n        ready #1  window attached #0  launcher #0\n')+' }\n';}
export function nativeLayout(state){return{attributes:{},children:[{attributes:{bundleName:app,accessibilityId:'42',hostWindowId:'7',hashcode:state.hash,
 id:state.id,type:'TextInput',text:state.masked&&state.text!==''?'••••':state.text,description:'',hint:'',bounds:state.bounds,
 enabled:String(state.enabled),visible:String(state.visible),clickable:'true',focused:String(state.focused),selected:'false',
 scrollable:'false',checkable:'false',checked:'false'},children:[]}]};}
export function harness(){
 const calls=[],mutations=[],diagnostics=[];
 const diagnostic=message=>diagnostics.push(message),files='/diagnostic';
 const state={text:'',clipboard:'',caret:0,focused:false,selected:false,app,width:400,height:800,rotation:0,id:'vilox-input',hash:'7:42',bounds:'[20,100][380,160]',enabled:true,visible:true,masked:false,
  abilityName:'EntryAbility',abilityState:'FOREGROUND',recordId:'495',startTime:'73266703'};
 const fixture=globalThis.harmonyFixture={socketServer:{},now:()=>Date.now(),hook:async()=>{},after:async()=>{},
  delegator:{async executeShellCommand(shell,timeout){
   if(shell==='aa dump -l')return call('lifecycleRead',[shell,timeout],()=>({exitCode:0,stdResult:fixture.lifecycleDump()}));
   return call('shell',[shell,timeout],()=>{state.app=shell.startsWith('aa force-stop')?'com.ohos.sceneboard':app;state.abilityState=shell.startsWith('aa force-stop')?'INITIAL':'FOREGROUND';return{exitCode:0,stdResult:shell.startsWith('aa force-stop')?'force stop process successfully.\n':'start ability successfully.\n'};},true);
  }}};
 fixture.lifecycleDump=()=>abilityLifecycleDump(state);
 fixture.layout=()=>nativeLayout(state);
 fixture.writeClipboard=(text,shareOption,mimeType)=>call('clipboard.setData',[text,shareOption,mimeType],()=>{state.clipboard=text;},true);
 async function call(name,args,action,mutation=false,current){
  if(current)current();calls.push({name,args});await fixture.hook(name,args);
  const result=await action();if(mutation)mutations.push(name);
  await fixture.after(name,args);if(current)current();return result;
 }
 function driverView(current){
  const component={};
  const facts={getId:()=>42,getKey:()=>state.id,getType:()=> 'TextInput',getText:()=>state.masked&&state.text!==''?'••••':state.text,
   isEnabled:()=>state.enabled,isClickable:()=>true,isScrollable:()=>false,isSelected:()=>false,isFocused:()=>state.focused};
  for(const [name,action]of Object.entries(facts))component[name]=()=>call('component.'+name,[],action,false,current);
  component.click=()=>call('component.click',[],()=>{state.focused=true;state.caret=Math.floor(state.text.length/2);},true,current);
  return{accessibilityScope:()=> 'all_windows',forObservation:check=>driverView(check),
   cleanup:drain=>call('cleanup',[drain],()=>{}),
   changeGeneration:()=>call('changeGeneration',[],()=>fixture.events?.token(),false,current),
   waitForChange:(token,maximumMs)=>call('waitForChange',[token,maximumMs],()=>fixture.events.wait(token,maximumMs),false,current),
   layout:purpose=>call('layout',[purpose],()=>({text:JSON.stringify(fixture.layout()),basis:'merged'}),false,current),
   screenshot:()=>call('screenshot',[],()=>new ArrayBuffer(24),false,current),
   findWindow:filter=>call('findWindow',[filter],()=>filter.bundleName&&filter.bundleName!==state.app?null:{
    getBundleName:()=>call('window.getBundleName',[],()=>state.app,false,current),
    isFocused:()=>call('window.isFocused',[],()=>true,false,current)},false,current),
   findComponents:(id,owner,check)=>call('findComponents',[id,owner],()=>{check();return[component];},false,current),
   getDisplaySize:()=>call('getDisplaySize',[],()=>({x:state.width,y:state.height}),false,current),
   getDisplayRotation:()=>call('getDisplayRotation',[],()=>state.rotation,false,current),
   click:(...args)=>call('click',args,()=>{},true,current),
   longClick:(...args)=>call('longClick',args,()=>{},true,current),
   doubleClick:(...args)=>call('doubleClick',args,()=>{},true,current),
   triggerCombineKeys:(...args)=>call('triggerCombineKeys',args,()=>{
    if(args[1]===2017)state.selected=true;
    if(args[1]===2082){state.caret=state.text.length;state.selected=false;}
    if(args[1]===2038){const caret=state.selected?0:state.caret;state.text=state.selected?state.clipboard:state.text.slice(0,caret)+state.clipboard+state.text.slice(caret);state.caret=caret+state.clipboard.length;state.selected=false;}
   },true,current),
   triggerKey:code=>call('triggerKey',[code],()=>{if(code===1)state.app='com.ohos.sceneboard';if(code===2055&&state.selected){state.text='';state.caret=0;state.selected=false;}},true,current),
   pressBack:()=>call('pressBack',[],()=>{},true,current),
   pressHome:()=>call('pressHome',[],()=>{state.app='com.ohos.sceneboard';state.abilityState='BACKGROUND';},true,current),
   swipe:(...args)=>call('swipe',args,()=>{},true,current),drag:(...args)=>call('drag',args,()=>{},true,current),
   waitForIdle:(...args)=>call('waitForIdle',args,()=>true,false,current),
   createPointers:points=>call('createPointers',[points],()=>({inject:speed=>call('inject',[speed],()=>true,true,current)}),false,current),
  };
 }
 const driver=driverView();const config={deviceId:'device',preparationId:'prepare_'+'b'.repeat(32),allowedApps:[app],listenHost:'127.0.0.1',port:37191};
 const runtime=new source.NativeRuntime(config,driver,files,diagnostic);let sequence=0;
 const id=()=>runtime.hello('device').session.sessionId;
 const command=(operation='type',params={},observation)=>({protocolVersion:'2.0.0',requestId:randomUUID(),sessionId:id(),sequence:String(++sequence),operation,params:{app,...params},...(params.selector?{targetGuard:{kind:'snapshot'}}:{}),...(observation?{observation:{captureSeq:observation.captureSeq,sessionId:observation.sessionId,appContext:observation.appContext,viewport:observation.viewport}}:{})});
 return{fixture,state,driver,config,runtime,calls,mutations,diagnostics,diagnostic,files,id,command,
  observe:(projection="combined")=>runtime.observe(id(),projection),status:()=>runtime.status(id()),stop:()=>runtime.stop(id()),
  async type(text,replace=true){const observation=await runtime.observe(id(),"combined");return runtime.execute(command('type',{selector:{nodeId:observation.tree[0].nodeId},text,replace},observation));}};
}
