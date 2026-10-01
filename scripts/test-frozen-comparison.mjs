import assert from 'node:assert/strict';
import {cp,mkdir,readFile,writeFile} from 'node:fs/promises';import path from 'node:path';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {startServer} from '../dist/server.js';import {compareMissionRuns} from '../dist/version-runs.js';import {adbPath} from '../packages/device/dist/index.js';
const [serial,sourceArg]=process.argv.slice(2);assert.match(serial??'',/^emulator-\d+$/);assert.ok(sourceArg);
assert.equal((await promisify(execFile)(await adbPath(),['-s',serial,'shell','getprop','ro.kernel.qemu'])).stdout.trim(),'1');
const source=path.resolve(sourceArg),prior=JSON.parse(await readFile(path.join(source,'report.json'),'utf8'));assert.equal(prior.passed,true);assert.equal(prior.serviceClosed,true);assert.equal(prior.work.current.captureNetwork,false);assert.equal(prior.work.current.allowAccountActions,false);
const output=path.resolve('../work/vela-enterprise-goal/frozen-comparison',`run-${Date.now()}`);await mkdir(output,{recursive:true});await cp(path.join(source,'store'),path.join(output,'store'),{recursive:true});
const backend=await startServer(path.join(output,'store')),report={source,serial,missions:[],passed:false};let failure;const started=performance.now();console.log(JSON.stringify({output}));
try{
 for(let iteration=0;iteration<2;iteration++){
  const began=performance.now(),mission=await backend.service.call('mission.replay',{missionId:prior.work.current.id,device:{id:serial,platform:'android',kind:'simulator',status:'device',name:'Android emulator'},authorizeTaskTools:true});
  console.log(JSON.stringify({iteration,missionId:mission.id}));await backend.service.missions.wait(mission.id);
  const result=await backend.service.store.get('missions',mission.id);report.missions.push({id:result.id,status:result.status,verdict:result.verdict,elapsedMs:performance.now()-began,taskIds:result.taskIds,runIds:result.runIds});
  assert.equal(result.verdict,'passed');
  for(const runId of result.runIds){const contract=await backend.service.store.get(`runs/${runId}`,'contract');assert.ok(contract.runtimeContext.appLocale);assert.ok(contract.runtimeContext.locale);const run=await backend.service.store.get('runs',runId);assert.equal(run.cleanup.status,'complete');}
  console.log(JSON.stringify(report.missions.at(-1)));
 }
 report.rows=await compareMissionRuns(backend.service.store,report.missions[0].id,[report.missions[1].id]);assert.ok(report.rows.length);assert.ok(report.rows.every(r=>r.status==='passed'));report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{try{await backend.close();report.closed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}report.elapsedMs=performance.now()-started;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({output,passed:report.passed,error:report.error}));}
if(failure)process.exitCode=1;
