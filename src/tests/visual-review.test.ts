import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile,chmod,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store} from '../store.js';
import {CheckSchema} from '../contracts.js';
import {CodexVisualReviewer} from '../visual-review.js';

test('the independent reviewer receives only its checkpoint and cannot inherit later case requirements',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-visual-scope-')),store=new Store(root);
 const captured=path.join(root,'review-input.txt'),binary=path.join(root,'reviewer-fixture');
 await writeFile(binary,`#!/usr/bin/env node
let input='';process.stdin.setEncoding('utf8');process.stdin.on('data',chunk=>input+=chunk);
process.stdin.on('end',()=>{
 require('node:fs').writeFileSync(${JSON.stringify(captured)},input);
 console.log(JSON.stringify({type:'item.completed',item:{type:'agent_message',text:JSON.stringify({verdict:'passed',reason:'fixture packet accepted',observations:['fixture checkpoint']})}}));
});
`);await chmod(binary,0o700);
 const previous=process.env.MTEST_CODEX_PATH;process.env.MTEST_CODEX_PATH=binary;
 try{
  await store.put('runs/run','contract',{case:{goal:'LATER_CASE_GOAL',design:{dataGoal:'LATER_INPUT_MUST_BE_EDITABLE'},checks:[{expected:'LATER_DESTINATION'}]},scenario:{hash:'input',rules:[{id:'r',body:{creative_id:'123'}}]}});
  const image=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/s1UAAAAASUVORK5CYII=','base64');
  await store.blob('run','now.png',image);
  const check=CheckSchema.parse({id:'entry-visible',kind:'visual',description:'Entry is visible',target:'entry',operator:'contains',expected:'visible entry',phase:'after_step',stepIndex:0});
  const result=await new CodexVisualReviewer(store).judge('run',check,{id:'now',at:new Date().toISOString(),deviceId:'fixture',appId:'app.fixture',width:1,height:1,tree:'',elements:[],screenshot:image.toString('base64')});
  assert.equal(result.verdict,'passed');assert.equal(result.checkId,check.id);
  const prompt=await readFile(captured,'utf8');
  for(const foreign of ['LATER_CASE_GOAL','LATER_INPUT_MUST_BE_EDITABLE','LATER_DESTINATION'])assert.equal(prompt.includes(foreign),false);
  const scope=JSON.parse(prompt.slice(prompt.indexOf(': ')+2,prompt.indexOf('. Evaluate it')));
  assert.deepEqual(scope,{id:check.id,description:check.description,target:check.target,operator:check.operator,expected:check.expected,phase:check.phase,stepIndex:check.stepIndex});
  assert.match(prompt,/cannot add acceptance criteria/);assert.match(prompt,/creative_id/);
 }finally{
  if(previous===undefined)delete process.env.MTEST_CODEX_PATH;else process.env.MTEST_CODEX_PATH=previous;
  await rm(root,{recursive:true,force:true});
 }
});

for(const mode of ['abort','timeout','descendant'] as const)test(`visual reviewer ${mode} waits for owned process shutdown`,{skip:process.platform==='win32'},async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-visual-stop-')),store=new Store(root),binary=path.join(root,'reviewer-fixture'),ready=path.join(root,'ready.json');
 await writeFile(binary,`#!/usr/bin/env node
const fs=require('node:fs');
process.on('SIGTERM',()=>{});
process.stdin.resume();
${mode==='descendant'?`const child=require('node:child_process').spawn(process.execPath,['-e',"process.on('SIGTERM',()=>{});setInterval(()=>{},1000)"],{stdio:['ignore',process.stdout,process.stderr]});
fs.writeFileSync(${JSON.stringify(ready)},JSON.stringify({pid:process.pid,child:child.pid}));
setTimeout(()=>{console.log(JSON.stringify({type:'item.completed',item:{type:'agent_message',text:JSON.stringify({verdict:'passed',reason:'fixture verdict',observations:['fixture evidence']})}}));process.exit(0)},100);`:`fs.writeFileSync(${JSON.stringify(ready)},JSON.stringify({pid:process.pid}));setInterval(()=>{},1000);`}
`);await chmod(binary,0o700);
 const previous=process.env.MTEST_CODEX_PATH;process.env.MTEST_CODEX_PATH=binary;
 const controller=new AbortController();let pids:number[]=[],judgment:Promise<any>|undefined;
 try{
  const image=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/s1UAAAAASUVORK5CYII=','base64');await store.blob('run','now.png',image);
  const check=CheckSchema.parse({id:'visual',kind:'visual',description:'visible',expected:'visible'});
  let settled=false;judgment=new CodexVisualReviewer(store,{timeoutMs:mode==='timeout'?500:5000,terminateTimeoutMs:150}).judge('run',check,{id:'now',at:new Date().toISOString(),deviceId:'fixture',appId:'app.fixture',width:1,height:1,tree:'',elements:[],screenshot:image.toString('base64')},undefined,controller.signal).then(result=>{settled=true;return result});
  const deadline=Date.now()+3000;let record:any;
  while(Date.now()<deadline){try{record=JSON.parse(await readFile(ready,'utf8'));break}catch{}await new Promise(resolve=>setTimeout(resolve,10));}
  assert.ok(record,'fixture process must start');pids=[record.pid,...(record.child?[record.child]:[])];
  if(mode==='abort'){
   controller.abort();await new Promise(resolve=>setTimeout(resolve,40));assert.equal(settled,false,'a stop request cannot release the caller before process exit');assert.doesNotThrow(()=>process.kill(record.pid,0));
  }
  const result=await judgment;
  assert.equal(result.verdict,mode==='descendant'?'passed':'inconclusive');
  if(mode!=='descendant')assert.match(result.reason,mode==='abort'?/取消/:/时间预算/);
  for(const pid of pids){
   const end=Date.now()+1000;let alive=true;
   while(Date.now()<end){try{process.kill(pid,0)}catch{alive=false;break}await new Promise(resolve=>setTimeout(resolve,10));}
   assert.equal(alive,false,`owned reviewer process ${pid} is still alive`);
  }
 }finally{
  controller.abort();for(const pid of pids)try{process.kill(pid,'SIGKILL')}catch{}
  await judgment;
  if(previous===undefined)delete process.env.MTEST_CODEX_PATH;else process.env.MTEST_CODEX_PATH=previous;
  await rm(root,{recursive:true,force:true});
 }
});
