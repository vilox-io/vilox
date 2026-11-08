import assert from 'node:assert/strict';
import { test } from 'node:test';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { source, harness, deferred, app } from './native-harness.mjs';

test('hello advertises the observation used by Engine admission and it returns an actual capture', async()=>{
 const h=harness(),cap=h.runtime.hello('device').capabilities.observe;
 assert.equal(cap.operation,'observe');assert.equal(cap.status,'available');assert.equal(cap.certaintyMode,'native_rpc');
 const capture=await h.observe();assert.equal(capture.appContext,app);assert.equal(capture.treeComplete,true);
 assert.equal(h.calls.some(call=>call.name==='screenshot'),true);
});

test('stop closes admission immediately but does not claim a pending SDK call or cleanup has stopped',async()=>{
 const h=harness(),entered=deferred(),release=deferred(),cleaning=deferred(),cleaned=deferred();
 h.fixture.hook=async name=>{if(name==='shell'){entered.resolve();await release.promise;}if(name==='cleanup'){cleaning.resolve();await cleaned.promise;}};
 const pending=h.runtime.execute(h.command('terminate'));await entered.promise;
 assert.equal(h.stop().state,'stopping');assert.equal(h.status().state,'stopping');
 assert.equal((await h.runtime.execute(h.command('terminate'))).code,'NATIVE_SESSION_STOPPING');
 await assert.rejects(h.runtime.open(h.id()),/NOT_STOPPED/);release.resolve();await cleaning.promise;
 assert.equal(h.status().state,'stopping');cleaned.resolve();const result=await pending;
 assert.equal(result.status,'interrupted');assert.equal(result.partial,true);assert.equal(h.status().state,'stopped');
 assert.equal(h.calls.filter(call=>call.name==='shell').length,1);
});
test('lost SDK completion requires replacement of the executor rather than reopening its session',async()=>{
 const h=harness();h.fixture.hook=async name=>{if(name==='shell')throw new Error('lost SDK reply');};
 const result=await h.runtime.execute(h.command('terminate'));
 assert.equal(result.status,'interrupted');assert.equal(result.code,'NATIVE_SDK_COMPLETION_UNCONFIRMED');
 assert.equal(h.status().state,'restart_required');assert.equal(h.stop().state,'restart_required');
 await assert.rejects(h.runtime.open(h.id()),/NOT_STOPPED/);
 assert.equal(h.calls.filter(call=>call.name==='shell').length,1);assert.equal(h.calls.some(call=>call.name==='cleanup'),false);
});
test('a failed cleanup holds the executor unavailable without returning a fabricated completion',async()=>{
 const h=harness();h.fixture.hook=async name=>{if(name==='cleanup')throw new Error('cleanup failed');};
 const result=await h.runtime.execute(h.command('terminate'));
 assert.equal(result.status,'interrupted');assert.equal(result.code,'NATIVE_CLEANUP_UNCONFIRMED');assert.equal(h.status().state,'restart_required');
});
test('busy and duplicate sequences are rejected once, never queued for later effects',async()=>{
 const s=new source.ExecutionSession('session'),first={sessionId:'session',requestId:'one',sequence:'1'};
 const task=s.begin(first);assert.throws(()=>s.begin({...first,sequence:'2',requestId:'two'}),/BUSY/);s.finish(task);
 assert.throws(()=>s.begin({...first,sequence:'2'}),/SEQUENCE/);assert.throws(()=>s.begin(first),/SEQUENCE/);
 const next=s.begin({...first,sequence:'3'});s.finish(next);assert.equal(s.status().state,'idle');
 assert.deepEqual(Object.keys(s).sort(),['active','id','restartRequired','sequence','stopping']);
});
test('control status remains available while an observation SDK call is pending',async()=>{
 const h=harness(),entered=deferred(),release=deferred();h.fixture.hook=async name=>{if(name==='findWindow'){entered.resolve();await release.promise;}};
 const pending=h.observe();await entered.promise;assert.equal(h.status().state,'running');assert.equal(h.stop().state,'stopping');
 release.resolve();await assert.rejects(pending);assert.equal(h.status().state,'stopped');assert.equal(h.runtime.executor.frames.length,0);
});
test('aa launch quotes every literal argument and cannot execute shell substitutions',()=>{
 const directory=fs.mkdtempSync(path.join(os.tmpdir(),'vilox-aa-'));
 try{
  fs.writeFileSync(path.join(directory,'aa'),'#!/bin/sh\nexec "$VILOX_TEST_NODE" -e \'process.stdout.write(JSON.stringify(process.argv.slice(1)))\' -- "$@"\n',{mode:0o700});
  const argumentsMap={empty:'',space:'two words',quote:`a'b"c`,unicode:'鸿蒙🙂',newline:'a\nb',shell:'$(touch '+directory+'/injected)'};
  const shell=source.abilityLaunchCommand(app,'EntryAbility',argumentsMap);
  const actual=JSON.parse(execFileSync('/bin/sh',['-c',shell],{env:{...process.env,PATH:directory+path.delimiter+process.env.PATH,VILOX_TEST_NODE:process.execPath},encoding:'utf8'}));
  const expected=['start','-b',app,'-a','EntryAbility'];for(const key of Object.keys(argumentsMap).sort())expected.push(...(argumentsMap[key]===''?['--psn',key]:['--ps',key,argumentsMap[key]]));
  assert.deepEqual(actual,expected);assert.equal(fs.existsSync(path.join(directory,'injected')),false);
 }finally{fs.rmSync(directory,{recursive:true,force:true});}
});
test('unrepresentable aa arguments reject before invoking the SDK',async()=>{
 for(const args of [{token:'\0secret'},{'':'x'},{'-b':'x'},{token:'-b'},{debugApp:'secret'}]){
  const h=harness();const result=await h.runtime.execute(h.command('launch',{abilityName:'EntryAbility',arguments:args}));
  assert.equal(result.status,'rejected');assert.equal(h.calls.some(call=>call.name==='shell'),false);
 }
});
test('background uses one official Home operation, then confirms the same PAGE before one foreground return',async()=>{
 const h=harness();const launched=await h.runtime.execute(h.command('launch',{abilityName:'EntryAbility',arguments:{source:'literal'}}));
 assert.equal(launched.status,'completed');assert.equal(h.calls.filter(call=>call.name==='shell').length,1);
 const observed=await h.observe();const result=await h.runtime.execute(h.command('background',{abilityName:'EntryAbility',launchType:'singleton',durationMs:0},observed));
 assert.equal(result.status,'completed');
 assert.deepEqual(h.calls.filter(call=>call.name==='pressHome'),[{name:'pressHome',args:[]}]);
 assert.equal(h.calls.some(call=>call.name==='triggerKey'),false);
 assert.equal(h.calls.filter(call=>call.name==='shell').length,2);
});
test('shell completion classification requires the actual process wait status and official whole line',()=>{
 assert.equal(source.abilityCommandCompletion({exitCode:0,stdResult:'start ability successfully.\n'},'launch'),'completed');
 assert.equal(source.abilityCommandCompletion({exitCode:256,stdResult:'error: failed to start ability.\n'},'launch'),'failed');
 for(const result of [undefined,{exitCode:-1,stdResult:''},{exitCode:9,stdResult:''},{exitCode:0,stdResult:'not start ability successfully.'}])assert.equal(source.abilityCommandCompletion(result,'launch'),'unconfirmed');
});

test('failed ability commands retain their own raw diagnostic without replaying or changing settlement',async t=>{
 const logs=[];t.mock.method(console,'error',line=>logs.push(line));
 for(const operation of ['launch','terminate']){
  const h=harness(),raw={exitCode:256,stdResult:'error: failed to start ability.\nerror: 10104001\n'};
  let calls=0;h.fixture.delegator.executeShellCommand=async()=>{calls++;return raw;};
  const command=h.command(operation,operation==='launch'?{abilityName:'EntryAbility'}:{});
  const reply=await h.runtime.execute(command);
  assert.equal(reply.status,'failed');assert.equal(calls,1);assert.equal(h.status().state,'idle');
  const diagnostic=JSON.parse(logs.at(-1).replace('VILOX_ABILITY_COMMAND_FAILURE ',''));
  assert.deepEqual(diagnostic,{requestId:command.requestId,operation,...raw});
 }
 assert.equal(logs.length,2);
});
