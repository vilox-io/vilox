import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Store} from '../dist/store.js';
import {HostSessions} from '../dist/sessions.js';
import {CodexVisualReviewer} from '../dist/visual-review.js';
import {ProjectSchema,CheckSchema,DeviceSchema,CaseSchema} from '../dist/contracts.js';

const [serial,contractPath,checkId]=process.argv.slice(2);
assert.match(serial??'',/^emulator-\d+$/);assert.ok(contractPath&&checkId,'Specify retained frozen contract and check ID');
const adb=path.join(process.env.ANDROID_HOME??'/Users/aeatho/Android/sdk','platform-tools/adb'),command=promisify(execFile);
assert.equal((await command(adb,['-s',serial,'shell','getprop','ro.kernel.qemu'],{timeout:15000})).stdout.trim(),'1');
const contract=JSON.parse(await readFile(contractPath,'utf8')),project=ProjectSchema.parse(contract.project),testCase=CaseSchema.parse(contract.case);
assert.equal(project.appId,'tv.danmaku.bili');assert.equal(project.platform,'android');assert.equal(project.model.kind,'host');
assert.ok(!contract.scenario&&!testCase.preconditions.length&&!testCase.unresolved.length);
const checks=contract.checks.map(check=>CheckSchema.parse(check)),check=checks.find(check=>check.id===checkId);
assert.ok(check?.kind==='visual'&&check.phase==='after_step','Select an existing frozen visual checkpoint');
const device=DeviceSchema.parse({id:serial,name:'Android simulator',platform:'android',kind:'simulator',status:'device'});
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/visual-checkpoint',`run-${Date.now()}`);
await mkdir(output,{recursive:true});const store=new Store(path.join(output,'store'));await store.init();
const sessions=new HostSessions(store,(runId,_project,check,obs,signal)=>new CodexVisualReviewer(store).judge(runId,check,obs,undefined,signal));
const report={scope:'Fresh Bilibili simulator screenshot, independent real-model judgment of one retained frozen checkpoint only; no navigation or full-case acceptance',sourceContract:path.resolve(contractPath),checkId,passed:false};
let runId,failure;const started=performance.now();
try{
 const created=await sessions.create(project,device,checks,{suiteId:'retained-visual-checkpoint',testCase});runId=created.run.id;report.runId=runId;
 report.result=await sessions.checkpoint(runId,checkId);assert.equal(report.result.verdict,'passed',JSON.stringify(report.result));report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 if(runId&&sessions.has(runId)){try{report.run=await sessions.cancel(runId,'Single-checkpoint reacceptance ended; later case steps were not executed');assert.equal(report.run.cleanup?.status,'complete')}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}}
 try{await sessions.close();report.closed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}
 report.totalMs=performance.now()-started;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');console.log(JSON.stringify({output,passed:report.passed,result:report.result,totalMs:report.totalMs}));
}
if(failure)process.exitCode=1;
