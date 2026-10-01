import test from 'node:test';
import assert from 'node:assert/strict';
import {RegressionDevicesSchema} from '../regression-devices.js';
import {TestWorks} from '../test-work.js';
import {VersionRuns} from '../version-runs.js';

const device={id:'simulator-1',name:'test',platform:'android',kind:'simulator',status:'device'};
test('regression pools accept more than twenty distinct devices without truncation',()=>{
 const devices=Array.from({length:32},(_,i)=>({...device,id:`simulator-${i}`}));
 assert.deepEqual(RegressionDevicesSchema.parse(devices),devices);
 assert.equal(RegressionDevicesSchema.safeParse([]).success,false);
});
test('duplicate identity is rejected even with different presentation or platform fields',()=>{
 const result=RegressionDevicesSchema.safeParse([device,{...device,name:'alias',platform:'ios'}]);
 assert.equal(result.success,false);
 if(!result.success)assert.deepEqual(result.error.issues[0]?.path,[1,'id']);
});
test('both public regression entrypoints reject duplicates before reading or persisting work',async()=>{
 let touched=false;
 const store=new Proxy({},{get(){touched=true;throw Error('storage must not be reached')}});
 const input={referenceMissionId:'ref',devices:[device,{...device}],allowAccountActions:false};
 const works=new TestWorks(store as any,async()=>{throw Error('dispatch must not be reached')});
 const versions=new VersionRuns(store as any,{} as any);
 await assert.rejects(works.regress({...input,authorizeTaskTools:true}),/不能重复分配/);
 await assert.rejects(versions.start({...input,workId:'work'}),/不能重复分配/);
 assert.equal(touched,false);
});
