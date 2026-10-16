import assert from 'node:assert/strict';
import test from 'node:test';
import {NativeActionScope} from '../../packages/device/dist/action-execution.js';
import {ActionRejectedError,UnknownActionOutcomeError,TargetChangedError} from '@vilox/device/integration';
import {HarmonyCliControl} from '../../packages/device/dist/harmony-cli-control.js';
import type {Element} from '@vilox/device/protocol';

test('native action cancellation is isolated across concurrent async scopes',async()=>{
 const scope=new NativeActionScope(),cancelled=new AbortController(),allowed=new AbortController();let started!:()=>void,release!:()=>void;
 const entered=new Promise<void>(resolve=>{started=resolve;}),gate=new Promise<void>(resolve=>{release=resolve;});
 const rejected=assert.rejects(scope.run({signal:cancelled.signal,deadline:Infinity},async()=>{started();await gate;await scope.step(async()=>{throw Error('Expired scope dispatched');},true);}),ActionRejectedError);
 await entered;cancelled.abort(Error('Cancelled'));
 const successful=scope.run({signal:allowed.signal,deadline:Infinity},()=>scope.step(async()=>42,true));
 release();await rejected;assert.equal(await successful,42);assert.equal(await scope.step(async()=>7),7,'A finished scope cannot leak into later calls');
});

test('a native pre-dispatch rejection keeps its original target-change contract',async()=>{
 const scope=new NativeActionScope();
 await assert.rejects(scope.run({deadline:Infinity},()=>scope.step(async()=>{throw new TargetChangedError('No input dispatched');},true)),TargetChangedError);
 await assert.rejects(scope.run({deadline:Infinity},async()=>{await scope.step(async()=>{},true);throw new ActionRejectedError('Later observation is unavailable');}),UnknownActionOutcomeError);
 await assert.rejects(scope.run({deadline:Infinity},()=>scope.step(async()=>{await scope.step(async()=>{},true);throw new ActionRejectedError('Guard failed after nested input');},true)),UnknownActionOutcomeError);
});

test('a declared unavailable helper receipt cannot become an unknown input outcome',async()=>{
 const scope=new NativeActionScope(),controller=new AbortController();
 await assert.rejects(scope.run({signal:controller.signal,deadline:Infinity},async()=>{assert.equal(await scope.step(async()=>false,true,completed=>completed===false),false);controller.abort();scope.check();}),ActionRejectedError);
});

test('Harmony cancellation after acknowledged focus cannot send clear keys or replacement text',async()=>{
 const scope=new NativeActionScope(),controller=new AbortController(),commands:string[][]=[];
 const target:Element={id:'field',nativeId:'native-field',packageName:'dev.vilox.demo',resourceId:'input',className:'TextInput',text:'existing',description:'',clickable:true,editable:true,visible:true,enabled:true,bounds:[0,100,100,150]};
 const control=new HarmonyCliControl('fixture',async(_serial,args)=>{
  if(args[1]==='--version')return'5.1.1.1';commands.push(args);controller.abort(Error('Cancelled after focus'));return'';
 },async()=>Buffer.from(JSON.stringify({attributes:{bundleName:target.packageName,focused:'true'},children:[{attributes:{hashcode:target.nativeId,id:target.resourceId,type:target.className,focused:'true',enabled:'true',text:target.text,bounds:'[0,100][100,150]'}}]})),undefined,scope);
 try{await assert.rejects(scope.run({signal:controller.signal,deadline:Infinity},()=>control.inputText(target,50,125,'replacement')),UnknownActionOutcomeError);assert.deepEqual(commands,[['uitest','uiInput','click','50','125']]);}
 finally{await control.close();}
});
