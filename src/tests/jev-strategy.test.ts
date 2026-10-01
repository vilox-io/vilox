import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {createJevStrategy} from '../strategies/jev.js';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {DeviceClient} from '@vela/device/client';
import {DeviceSessionClient,DeviceOperationError} from '@vela/device';
import {LocalDriver} from './support/device-runtime-fixture.js';
import {executeCase} from '@vela/wright';
async function fixture(t:any){
 const root=await mkdtemp(path.join(os.tmpdir(),'mtest-jev-'));
 const device={id:path.basename(root),name:'local fake driver',platform:'android' as const,kind:'physical' as const,status:'device'};
 const driver=new LocalDriver(device),daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver}),client=new DeviceClient(root);
 t.after(async()=>{client.close();await daemon.close();});
 const session=new DeviceSessionClient(client,await client.call('open',{deviceId:device.id,appId:driver.appId,owner:'policy-test'}));
 return{driver,session};
}
function answer(body:any,operation:string){
 const answers=Object.fromEntries(Object.entries(body.questions).map(([key,q]:[string,any])=>{
  const choice=key==='operation'?operation:Object.keys(q.criteria)[0]!;
  return[key,{type:'choice',choice,confidence:1,probabilities:Object.fromEntries(Object.keys(q.criteria).map(id=>[id,id===choice?1:0]))}];
 }));return Buffer.from(JSON.stringify({model:'local-fixture',answers}));
}
test('pinned Jev policy maps candidates to owned runtime refs, and unknown dispatch is not replayed',async t=>{
 const {driver,session}=await fixture(t);let decisions=0;
 const strategy=await createJevStrategy({request:async({body})=>{
  decisions++;assert.equal(body.questions.operation.criteria.HOME,undefined);assert.equal(body.questions.operation.criteria.ENTER,undefined);
  assert.equal(body.questions.operation.criteria.TYPE_TEXT,undefined);return answer(body,'TAP');
 }});
 const snapshot=await session.snapshot({compact:false});const decision=await strategy.decide('点击下载按钮',snapshot,[],[]);
 assert.equal(decision.action?.type,'tap');assert.ok('ref' in decision.action!);
 driver.failAfterAction=true;
 const result=await executeCase(session,{id:'tap',title:'tap',goal:'点击下载按钮',steps:[],checks:[{id:'shown',description:'独立状态',source:'fixture',condition:{selector:{text:'下载'}}}]},undefined,strategy);
 assert.equal(result.verdict,'uncertain');assert.equal(driver.actions.length,1);assert.equal(decisions,2);
});
test('model DONE is not a pass; independent missing state still fails',async t=>{
 const {session,driver}=await fixture(t);
 const strategy=await createJevStrategy({request:async({body})=>answer(body,'DONE')});
 const result=await executeCase(session,{id:'done',title:'done',goal:'显示不存在的结果',steps:[],checks:[{id:'state',description:'结果',source:'independent fixture',condition:{selector:{text:'missing'},timeoutMs:100,stableMs:0}}]},undefined,strategy);
 assert.equal(result.verdict,'failed');assert.equal(driver.actions.length,0);assert.equal(result.decisions?.length,1);
});
test('unavailable observation never reaches model and cancellation stays cancelled',async t=>{
 const {session}=await fixture(t);let calls=0;
 const strategy=await createJevStrategy({request:async()=>{calls++;throw Error('must not call');}});
 const snapshot=await session.snapshot({compact:false});
 await assert.rejects(strategy.decide('test',{...snapshot,treeError:'collector failed'},[],[]),/usable/);assert.equal(calls,0);
 session.wait=async()=>{throw new DeviceOperationError({id:'cancel',sessionId:session.info.id,method:'wait',requestHash:'test',startedAt:new Date().toISOString(),status:'cancelled'});};
 const result=await executeCase(session,{id:'cancel',title:'cancel',steps:[],checks:[{id:'state',description:'state',source:'fixture',condition:{selector:{text:'下载'}}}]});
 assert.equal(result.verdict,'cancelled');
});

test('partial native trees can provide guarded action candidates without becoming success evidence',async t=>{
 const {session}=await fixture(t);const strategy=await createJevStrategy({request:async({body})=>answer(body,'TAP')});const snapshot=await session.snapshot({compact:false});
 const decision=await strategy.decide('click download',{...snapshot,treeComplete:false},[],[]);assert.equal(decision.status,'action');assert.equal(decision.action?.type,'tap');
});
