import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {cp,mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {adbPath} from '../packages/device/dist/index.js';

const [serial,sourceDirectory]=process.argv.slice(2);
assert.match(serial??'',/^emulator-\d+$/,'An explicit Android emulator is required');
assert.ok(sourceDirectory,'Provide a completed natural-task acceptance directory');
const exec=promisify(execFile),adb=await adbPath();
assert.equal((await exec(adb,['-s',serial,'shell','getprop','ro.kernel.qemu'])).stdout.trim(),'1');
const source=path.resolve(sourceDirectory),previous=JSON.parse(await readFile(path.join(source,'report.json'),'utf8'));
assert.equal(previous.passed,true);assert.equal(previous.serviceClosed,true);
assert.equal(previous.work.current.captureNetwork,false);assert.equal(previous.work.current.allowAccountActions,false);
assert.equal(previous.work.current.runIds.length,1);
const output=path.resolve('../work/vela-enterprise-goal/verified-replay',`run-${Date.now()}`);
await mkdir(output,{recursive:true});await cp(path.join(source,'store'),path.join(output,'store'),{recursive:true});
const store=new Store(path.join(output,'store')),service=new Service(store);
const report={source,serial,scope:'Same frozen navigation case, fresh observations and checks; no model or network; copied source store',runs:[],passed:false};
let failure;
try{
 const replay=await service.call('replay.record',{runId:previous.work.current.runIds[0]});
 assert.equal(replay.allowAccountActions,false);report.replay=replay;
 const original=await store.get('runs',replay.sourceRunId),expected=original.results.flatMap(r=>r.checks.map(c=>c.checkId)).sort();
 for(let iteration=0;iteration<3;iteration++){
  const began=performance.now();
  const run=await service.call('replay.run',{id:replay.id,device:{id:serial,name:'Android emulator',platform:'android',kind:'simulator',status:'device'},authorizeTaskTools:true});
  const elapsedMs=performance.now()-began;
  const paused=(await store.events(run.id)).find(e=>e.type==='replay_paused');
  report.runs.push({runId:run.id,elapsedMs,status:run.status,verdict:run.verdict,cleanup:run.cleanup,results:run.results,replayPause:paused?.data});
  console.log(JSON.stringify({iteration,elapsedMs,verdict:run.verdict}));
  assert.equal(run.status,'completed');assert.equal(run.verdict,'passed');assert.equal(run.cleanup.status,'complete');
  const checks=run.results.flatMap(r=>r.checks);assert.deepEqual(checks.map(c=>c.checkId).sort(),expected);
  assert.ok(checks.every(c=>c.verdict==='passed'&&c.evidenceIds.length>0));
 }
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 try{await service.close();report.closed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({output,passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
