import assert from 'node:assert/strict';
import {cp,mkdir,readFile,writeFile} from 'node:fs/promises';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';import path from 'node:path';
import {startServer} from '../dist/server.js';import {adbPath} from '../packages/device/dist/index.js';
const [serial,sourceArg]=process.argv.slice(2);const expectFast=process.argv.includes('--expect-fast');assert.match(serial??'',/^emulator-\d+$/);assert.ok(sourceArg);
assert.equal((await promisify(execFile)(await adbPath(),['-s',serial,'shell','getprop','ro.kernel.qemu'])).stdout.trim(),'1');
const source=path.resolve(sourceArg),prior=JSON.parse(await readFile(path.join(source,'report.json'),'utf8'));assert.equal(prior.passed,true);assert.equal(prior.serviceClosed,true);assert.equal(prior.work.current.captureNetwork,false);assert.equal(prior.work.current.allowAccountActions,false);
const output=path.resolve('../work/vela-enterprise-goal/replay-handoff',`run-${Date.now()}`);await mkdir(output,{recursive:true});await cp(path.join(source,'store'),path.join(output,'store'),{recursive:true});
const backend=await startServer(path.join(output,'store')),report={source,serial,passed:false};let failure;const started=performance.now();
try{
 const work=await backend.service.call('work.regress',{referenceMissionId:prior.work.current.id,devices:[{id:serial,platform:'android',kind:'simulator',status:'device',name:'Android emulator'}],authorizeTaskTools:true});
 report.workId=work.id;console.log(JSON.stringify({output,workId:work.id}));
 const entry=work.entries.at(-1);assert.equal(entry.kind,'regression');
 await backend.service.versions.wait(entry.id);
 report.work=await backend.service.call('work.get',{id:work.id});
 report.version=await backend.service.store.get('version-runs',entry.id);
 const missions=await Promise.all(report.version.missionIds.map(id=>backend.service.store.get('missions',id)));report.missions=missions;report.expectedPath=expectFast?'verified-replay':'planner-handoff';
 report.handoffs=[];
 for(const mission of missions)for(const runId of mission.runIds)report.handoffs.push(...(await backend.service.store.events(runId)).filter(e=>e.type==='replay_handoff'));
 if(expectFast){assert.equal(report.handoffs.length,0,'Expected direct verified replay');assert.ok(missions.length>0);assert.ok(missions.every(m=>(m.taskIds??[]).length===0),'Fast regression must not spawn a model task');}
 else assert.equal(report.handoffs.length,1,'This acceptance requires an actual safe planner handoff');
 assert.equal(report.version.verdict,'passed');assert.ok(report.version.rows.every(r=>r.status==='passed'));
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{try{await backend.close();report.closed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}report.elapsedMs=performance.now()-started;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({output,passed:report.passed,error:report.error}));}
if(failure)process.exitCode=1;
