import test from 'node:test';
import assert from 'node:assert/strict';
import {collectDefinitions,executeDefinition,test as viloxTest,SuiteLifecycle} from '../../packages/wright/dist/authoring/dsl.js';
import {FixtureCleanupError,WorkerFixtures} from '../../packages/wright/dist/authoring/fixtures.js';
import {CodeExecutionError} from '../../packages/wright/dist/execution.js';
import type {TestRuntime} from '@vilox/wright';

function deferred(){let resolve!:()=>void;const promise=new Promise<void>(yes=>resolve=yes);return{promise,resolve};}
function runtime(deadline=Date.now()+10000):TestRuntime{return{signal:new AbortController().signal,deadline,action:async()=>{},check:async()=>{},observe:async()=>{throw new Error('Unexpected observation');},event:async()=>{}};}

test('timed-out authored bodies and beforeEach callbacks keep referenced fixtures live and fence broader teardown',async()=>{
 for(const phase of ['body','beforeEach'] as const){
  const entered=deferred(),gate=deferred(),events:string[]=[],state={closed:false,touchedClosed:false};
  const extended=viloxTest.extend<{parent:string;resource:{touch():void}}>({
   parent:{scope:'worker',deps:[],setup:async(_fixtures,use)=>{events.push('worker open');try{await use('parent');}finally{events.push('worker closed');}}},
   resource:{deps:['parent'],setup:async(_fixtures,use)=>{events.push('test open');try{await use({touch:()=>{state.touchedClosed=state.closed;}});}finally{state.closed=true;events.push('test closed');}}},
  });
  const [definition]=await collectDefinitions(process.cwd(),async()=>{
   if(phase==='beforeEach')extended.beforeEach(async({resource})=>{events.push('beforeEach');entered.resolve();await gate.promise;resource.touch();events.push('late hook');});
   extended.afterEach(async()=>{events.push('afterEach');});extended.afterAll(async()=>{events.push('afterAll');});
   extended('stuck '+phase,{id:'stuck_'+phase},async({resource})=>{events.push('body');if(phase==='body'){entered.resolve();await gate.promise;resource.touch();events.push('late body');}});
  });
  const running=executeDefinition(definition!,runtime(Date.now()+100),{},30);void running.catch(()=>{});
  try{
   await Promise.race([entered.promise,running.then(()=>{throw new Error('Returned before admission');},error=>{throw error;})]);
   await assert.rejects(running,(error:unknown)=>error instanceof CodeExecutionError&&error.cleanup==='unknown');
   assert.equal(state.closed,false);assert.equal(events.includes('worker closed'),false);assert.equal(events.includes('afterEach'),false);assert.equal(events.includes('afterAll'),false);
   if(phase==='beforeEach')assert.equal(events.includes('body'),false);
  }finally{gate.resolve();await new Promise(resolve=>setImmediate(resolve));}
  assert.equal(state.touchedClosed,false);
 }
});

test('unsettled beforeAll callbacks fence afterAll and worker fixture teardown when their test deadline ends',async()=>{
 const entered=deferred(),gate=deferred(),events:string[]=[],state={closed:false,touchedClosed:false};
 const extended=viloxTest.extend<{parent:{touch():void}}>({parent:{scope:'worker',deps:[],setup:async(_fixtures,use)=>{events.push('worker open');try{await use({touch:()=>{state.touchedClosed=state.closed;}});}finally{state.closed=true;events.push('worker closed');}}}});
 const [definition]=await collectDefinitions(process.cwd(),async()=>{
  extended.beforeAll(async({parent})=>{events.push('beforeAll');entered.resolve();await gate.promise;parent.touch();events.push('late beforeAll');});
  extended.afterAll(async()=>{events.push('afterAll');});extended('unentered body',{id:'before_all_ownership'},async()=>{events.push('body');});
 });
 const running=executeDefinition(definition!,runtime(Date.now()+100),{},30);void running.catch(()=>{});
 try{
  await Promise.race([entered.promise,running.then(()=>{throw new Error('Returned before hook admission');},error=>{throw error;})]);
  await assert.rejects(running,(error:unknown)=>error instanceof CodeExecutionError&&error.cleanup==='unknown');
  assert.deepEqual(events,['worker open','beforeAll']);assert.equal(state.closed,false);
 }finally{gate.resolve();await new Promise(resolve=>setImmediate(resolve));}
 assert.equal(state.touchedClosed,false);
});

test('suite close cannot admit another setup hook or teardown while an admitted beforeAll is unfinished',async()=>{
 const entered=deferred(),gate=deferred(),events:string[]=[],workers=new WorkerFixtures(),suites=new SuiteLifecycle();
 const [definition]=await collectDefinitions(process.cwd(),async()=>{
  viloxTest.beforeAll(async()=>{events.push('first beforeAll');entered.resolve();await gate.promise;});
  viloxTest.beforeAll(async()=>{events.push('second beforeAll');});viloxTest.afterAll(async()=>{events.push('afterAll');});viloxTest('direct suite close',{id:'direct_suite_close'},async()=>{});
 });
 const live=runtime(),entering=suites.enter(definition!,workers,{},live,live.signal);void entering.catch(()=>{});await entered.promise;
 try{
  const errors=await suites.close(AbortSignal.timeout(30),live);assert.ok(errors.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown'));assert.deepEqual(events,['first beforeAll']);
  gate.resolve();await assert.rejects(entering,/Suite setup was interrupted/);assert.deepEqual(events,['first beforeAll']);
  const repeated=await suites.close(AbortSignal.timeout(30),live);assert.equal(repeated,errors);assert.deepEqual(events,['first beforeAll']);
 }finally{gate.resolve();await entering.catch(()=>{});}
});

test('successful and settled failed authored callbacks tear down each admitted scope exactly once',async()=>{
 for(const fail of [false,true]){
  const events:string[]=[],extended=viloxTest.extend<{parent:string;resource:string}>({
   parent:{scope:'worker',deps:[],setup:async(_fixtures,use)=>{events.push('worker open');try{await use('parent');}finally{events.push('worker closed');}}},
   resource:{deps:['parent'],setup:async(_fixtures,use)=>{events.push('test open');try{await use('resource');}finally{events.push('test closed');}}},
  });
  const [definition]=await collectDefinitions(process.cwd(),async()=>{
   extended.beforeAll(async()=>{events.push('beforeAll');});extended.beforeEach(async()=>{events.push('beforeEach');});
   extended.afterEach(async()=>{events.push('afterEach');});extended.afterAll(async()=>{events.push('afterAll');});
   extended('settled callbacks',{id:fail?'settled_failure':'settled_success'},async()=>{events.push('body');if(fail)throw new Error('settled body failure');});
  });
  if(fail)await assert.rejects(executeDefinition(definition!,runtime(),{},50),(error:unknown)=>error instanceof CodeExecutionError&&error.cleanup==='complete'&&/settled body failure/.test(error.message));
  else await executeDefinition(definition!,runtime(),{},50);
  assert.deepEqual(events,['worker open','beforeAll','test open','beforeEach','body','afterEach','test closed','afterAll','worker closed']);
 }
});

test('concurrent suite close callers share an unknown fence after late beforeAll completion',async()=>{
 const entered=deferred(),gate=deferred(),events:string[]=[],workers=new WorkerFixtures(),suites=new SuiteLifecycle();
 const [definition]=await collectDefinitions(process.cwd(),async()=>{
  viloxTest.beforeAll(async()=>{events.push('beforeAll');entered.resolve();await gate.promise;});
  viloxTest.afterAll(async()=>{events.push('afterAll');});viloxTest('single final setup hook',{id:'concurrent_suite_close'},async()=>{});
 });
 const live=runtime(),admission=suites.enter(definition!,workers,{},live,live.signal);void admission.catch(()=>{});await entered.promise;
 try{
  const first=suites.close(AbortSignal.timeout(30),live),second=suites.close(AbortSignal.timeout(500),live);assert.equal(first,second);
  const errors=await first;assert.ok(errors.some(error=>error instanceof FixtureCleanupError&&error.cleanup==='unknown'));
  gate.resolve();await assert.rejects(admission,/Suite setup was interrupted/);assert.equal(await second,errors);assert.deepEqual(events,['beforeAll']);
  assert.equal(await suites.close(AbortSignal.timeout(50),live),errors);assert.deepEqual(events,['beforeAll']);
 }finally{gate.resolve();await admission.catch(()=>{});}
});

test('floating attachment persistence and failures remain owned before fixture release',async()=>{
 for(const fail of [false,true]){
  const admitted=deferred(),gate=deferred(),events:string[]=[],extended=viloxTest.extend<{resource:string}>({resource:{deps:[],setup:async(_,use)=>{try{await use('owned');}finally{events.push('fixture released');}}}});
  const [definition]=await collectDefinitions(process.cwd(),async()=>extended('floating attachment',{id:fail?'attach_failed':'attach_passed'},async({testInfo})=>{void testInfo.attach('slow',{contentType:'text/plain',body:'evidence'}).catch(()=>{});}));
  let settled=false;const running=executeDefinition(definition!,{...runtime(),attach:async()=>{events.push('attach started');admitted.resolve();await gate.promise;events.push('attach settled');if(fail)throw Error('Attachment persistence failed');}}, {},500).finally(()=>{settled=true;});void running.catch(()=>{});
  try{await admitted.promise;await new Promise(resolve=>setImmediate(resolve));assert.equal(settled,false);assert.equal(events.includes('fixture released'),false);gate.resolve();
   if(fail)await assert.rejects(running,(error:unknown)=>error instanceof CodeExecutionError&&error.cleanup==='complete'&&/Attachment persistence failed/.test(error.message));else await running;
   assert.deepEqual(events,['attach started','attach settled','fixture released']);
  }finally{gate.resolve();await running.catch(()=>{});}
 }
});

test('attachment admission remains bound to its original lifecycle across later attempts and expired cleanup',async()=>{
 let previous:import('@vilox/wright').TestInfo|undefined;const writes:string[]=[];
 const definitions=await collectDefinitions(process.cwd(),async()=>{
  viloxTest('capture info',{id:'capture_attachment_info'},async({testInfo})=>{previous=testInfo;});
  viloxTest('next epoch',{id:'attachment_next_epoch'},async({testInfo})=>{await assert.rejects(previous!.attach('stale',{contentType:'text/plain',body:'no write'}),/owner has ended/);await testInfo.attach('current',{contentType:'text/plain',body:'current'});});
 });
 const live={...runtime(),attach:async(name:string)=>{writes.push(name);}};
 for(const definition of definitions)await executeDefinition(definition,live,{},100);
 await assert.rejects(previous!.attach('finished',{contentType:'text/plain',body:'no write'}),/owner has ended/);assert.deepEqual(writes,['current']);
 const entered=deferred(),gate=deferred(),attempted=deferred();let info:import('@vilox/wright').TestInfo|undefined;
 const [expired]=await collectDefinitions(process.cwd(),async()=>{
  viloxTest.afterEach(async({testInfo})=>{info=testInfo;entered.resolve();await gate.promise;await assert.rejects(testInfo.attach('expired',{contentType:'text/plain',body:'no write'}),/owner has ended|cleanup budget/);attempted.resolve();});
  viloxTest('expired cleanup',{id:'attachment_expired_cleanup'},async()=>{});
 });
 const running=executeDefinition(expired!,live,{},30);void running.catch(()=>{});await entered.promise;
 try{await assert.rejects(running,(error:unknown)=>error instanceof CodeExecutionError&&error.cleanup==='unknown');await assert.rejects(info!.attach('expired-direct',{contentType:'text/plain',body:'no write'}),/owner has ended|cleanup budget/);gate.resolve();await attempted.promise;assert.deepEqual(writes,['current']);}
 finally{gate.resolve();await running.catch(()=>{});}
});

test('bounded afterEach diagnostic attachments remain valid during failed-body teardown',async()=>{
 const writes:string[]=[];
 const [definition]=await collectDefinitions(process.cwd(),async()=>{
  viloxTest.afterEach(async({testInfo})=>{await testInfo.attach('diagnostic',{contentType:'text/plain',body:'failure evidence'});});
  viloxTest('failed body diagnostic',{id:'attachment_teardown_audit'},async()=>{throw Error('Expected body failure');});
 });
 await assert.rejects(executeDefinition(definition!,{...runtime(),attach:async(name:string)=>{writes.push(name);}}, {},100),/Expected body failure/);assert.deepEqual(writes,['diagnostic']);
});
