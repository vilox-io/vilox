import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {CaseExecutor,CaseSchema,EvidenceCollector,ProjectSchema,RunSpecSchema,VerdictEngine,WrightCorePolicy,type Check} from '@vilox/wright';
import {UnknownActionOutcomeError,type Action,type Device,type Driver,type Observation} from '@vilox/device/integration';
import {Store} from '../store.js';

const appId='dev.vilox.checkpoint',device:Device={id:'checkpoint-fixture',platform:'android',name:'Checkpoint fixture',kind:'simulator',status:'device'};
const project=ProjectSchema.parse({id:'checkpoint',name:'Checkpoint',appId,platform:'android',updatedAt:new Date().toISOString()});
class CheckpointDriver implements Driver {
 readonly device=device;actions=0;reads=0;unknown=false;complete=true;
 async launch(){}async close(){}
 async observe():Promise<Observation>{return{id:'obs_'+ ++this.reads,deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',treeComplete:this.complete,elements:[]};}
 async act(_action:Action){this.actions++;if(this.unknown)throw new UnknownActionOutcomeError('Native ACK unavailable');}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'complete' as const})};}
}
async function fixture(){const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-checkpoint-')),store=new Store(directory);await store.init();const driver=new CheckpointDriver(),spec=RunSpecSchema.parse({id:'checkpoint_run',projectId:project.id,planId:'plan',caseIds:['case'],deviceId:device.id,platform:'android',appId,caseTimeoutMs:3000,caseMaxActions:4,createdAt:new Date().toISOString()});return{store,driver,spec,close:async()=>{store.close();await rm(directory,{recursive:true,force:true});}};}
const foreground=(id:string,extra:Partial<Check>={})=>({id,kind:'foreground',description:id,expected:appId,...extra});
function planned(gate:Record<string,unknown>){return CaseSchema.parse({id:'case',title:'Back must restore the panel',goal:'Only act on a verified restored state',steps:[{id:'first',title:'First back',action:{type:'back'}},{id:'dependent',title:'Back from the restored panel',action:{type:'back'}}],checks:[foreground('final'),{id:'gate',description:'Panel restored',phase:'after_step',afterStepId:'first',...gate},foreground('peer',{phase:'after_step',afterStepId:'first'}),foreground('later',{phase:'after_step',afterStepId:'dependent'})]});}

for(const verdict of ['failed','inconclusive','blocked'] as const)test(`a ${verdict} plan checkpoint stops dependent input and reports all declared checks`,async()=>{
 const f=await fixture();try{
  const gate=verdict==='blocked'?{kind:'network_field',target:'https://fixture.invalid/result',field:'/ready',expected:true}:verdict==='inconclusive'?{kind:'ui_element',elementSelector:{resourceId:'panel'},operator:'absent'}:{kind:'foreground',expected:'dev.vilox.other'};
  if(verdict==='inconclusive')f.driver.complete=false;
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project),result=await executor.execute(planned(gate));
  assert.equal(result.verdict,verdict);assert.equal(result.status,'blocked');assert.equal(result.outcome,undefined);assert.equal(f.driver.actions,1,'Dependent Back must not be dispatched');
  assert.deepEqual(result.checks.map(check=>[check.checkId,check.verdict]),[['final','blocked'],['gate',verdict],['peer','passed'],['later','blocked']]);
  for(const id of ['final','later'])assert.match(result.checks.find(check=>check.checkId===id)!.reason,/checkpoint gate/);
  const events=await f.store.events(f.spec.id);assert.deepEqual(events.filter(event=>event.type==='check_completed').map(event=>(event.data as any).result.checkId),['gate','peer']);
  assert.equal(events.filter(event=>event.type==='action_intent').length,1);
 }finally{await f.close();}
});

test('passing checkpoints permit the next action and preserve definition order',async()=>{
 const f=await fixture();try{
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(planned({kind:'foreground',expected:appId}));
  assert.equal(result.verdict,'passed');assert.equal(result.status,'completed');assert.equal(f.driver.actions,2);assert.deepEqual(result.checks.map(check=>check.checkId),['final','gate','peer','later']);
 }finally{await f.close();}
});

test('an unknown action remains inconclusive and cannot be turned into a checkpoint failure',async()=>{
 const f=await fixture();try{
  f.driver.unknown=true;
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(planned({kind:'foreground',expected:'dev.vilox.other'}));
  assert.equal(result.verdict,'inconclusive');assert.equal(result.outcome,'action_unknown');assert.equal(f.driver.actions,1);assert.equal(result.checks.length,4);assert.ok(result.checks.every(check=>check.verdict==='blocked'));
  assert.equal((await f.store.events(f.spec.id)).filter(event=>event.type==='check_completed').length,0);
 }finally{await f.close();}
});


test('a later checkpoint acquisition error retains earlier completed checks and stops all dependent input',async()=>{
 const f=await fixture();try{
  const observe=f.driver.observe.bind(f.driver);f.driver.observe=async()=>{if(f.driver.reads>=2)throw Error('Fixture USB read failed');return observe();};
  const testCase=CaseSchema.parse({id:'case',title:'Keep completed checkpoint evidence',goal:'Preserve the first result when the second capture fails',steps:[{id:'current',title:'Observe only',action:{type:'observe',screenshot:false,tree:true}},{id:'dependent',title:'Must not dispatch',action:{type:'back'}}],checks:[foreground('first',{phase:'after_step',afterStepId:'current'}),{id:'second',kind:'ui_locator',description:'Fresh result',phase:'after_step',afterStepId:'current',elementSelector:{resourceId:'result'},locatorProperty:'visible',expected:true},foreground('final')]});
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(testCase);
  assert.equal(result.verdict,'inconclusive');assert.equal(result.outcome,undefined,'Read failure does not claim unknown UI input');assert.match(result.error!,/Fixture USB read failed/);assert.equal(f.driver.actions,0);
  assert.deepEqual(result.checks.map(check=>[check.checkId,check.verdict]),[['first','passed'],['second','blocked'],['final','blocked']]);assert.ok(result.checks[0]!.evidenceIds.length>0);
  assert.equal((await f.store.events(f.spec.id)).filter(event=>event.type==='action_intent').length,0);
 }finally{await f.close();}
});
