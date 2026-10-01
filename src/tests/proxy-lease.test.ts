import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {execFileSync} from 'node:child_process';
import {DeviceLock} from '../devices.js';
import { AndroidProxyLease, proxyRecoveryStatus, type ProxyTransport } from '../proxy-lease.js';
import { Store } from '../store.js';

async function fixture(){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-proxy-')));await store.init();
  const state={proxy:':0',mapping:'tcp:38001 tcp:41000',removes:0,retainMapping:false};
  const transport:ProxyTransport={
    async shell(args){
      if(args[1]==='get')return Buffer.from(state.proxy);
      if(args[1]==='put')state.proxy=args[4]!;
      if(args[1]==='delete')state.proxy='null';
      return Buffer.alloc(0);
    },
    async adb(args){
      if(args[1]==='tcp:0')return Buffer.from('38001');
      if(args[1]==='--list')return Buffer.from('device '+state.mapping);
      if(args[1]==='--remove'){state.removes++;if(!state.retainMapping)state.mapping='';}
      return Buffer.alloc(0);
    },
  };
  const lease=new AndroidProxyLease(store,{id:'device',name:'test',platform:'android',kind:'physical',status:'device'},transport);
  return{store,state,lease,transport};
}
test('owned proxy route restores exact original setting and only its tunnel',async()=>{
  const {state,lease}=await fixture();
  await lease.attach('run','127.0.0.1:41000');assert.equal(state.proxy,'127.0.0.1:38001');
  await lease.verify();await lease.restore();assert.equal(state.proxy,':0');assert.equal(state.removes,1);
  await lease.restore();assert.equal(state.removes,1);
});
test('another owner changing proxy is preserved and reported instead of overwritten',async()=>{
  const {state,lease,store}=await fixture();await lease.attach('run','127.0.0.1:41000');
  state.proxy='192.0.2.1:8888';await assert.rejects(()=>lease.verify(),/changed/);
  await assert.rejects(()=>lease.restore(),/ownership changed/);assert.equal(state.proxy,'192.0.2.1:8888');
  assert.equal(state.removes,0);assert.ok((await store.events('run')).some(e=>e.type==='proxy_restore_conflict'));
});
test('a missing tunnel cannot count as a valid attached proxy',async()=>{
  const {state,lease}=await fixture();await lease.attach('run','127.0.0.1:41000');
  state.mapping='';await assert.rejects(()=>lease.verify(),/tunnel/);await lease.restore();
});
test('lease persistence failure removes allocated tunnel before returning',async()=>{
  const {state,lease,store}=await fixture();
  store.put=async()=>{throw new Error('disk full');};
  await assert.rejects(()=>lease.attach('run','127.0.0.1:41000'),/disk full/);
  assert.equal(state.proxy,':0');assert.equal(state.removes,1);
});

test('successful remove command cannot mark a still-present reverse tunnel restored',async()=>{
 const {state,lease,store}=await fixture();
 await lease.attach('run','127.0.0.1:41000');state.retainMapping=true;
 await assert.rejects(lease.restore(),/remains after removal/);
 assert.equal(state.proxy,':0');
 assert.equal((await store.list<any>('proxy-leases'))[0].state,'attached');
 assert.equal((await store.events('run')).some(e=>e.type==='proxy_restored'),false);
 state.retainMapping=false;await lease.restore();
 assert.equal((await store.list<any>('proxy-leases'))[0].state,'restored');assert.equal(state.removes,2);
});
test('a replaced reverse mapping is preserved while the owned proxy setting is restored',async()=>{
 const {state,lease,store}=await fixture();await lease.attach('run','127.0.0.1:41000');
 state.mapping='tcp:38001 tcp:42000';await lease.restore();
 assert.equal(state.mapping,'tcp:38001 tcp:42000');assert.equal(state.removes,0);
 assert.equal(state.proxy,':0');assert.equal((await store.list<any>('proxy-leases'))[0].state,'restored');
});

const recoveryDevice={id:'device',name:'test',platform:'android' as const,kind:'simulator' as const,status:'device'};
const exitedPid=()=>Number(execFileSync(process.execPath,['-e','process.stdout.write(String(process.pid))']).toString());
test('persisted proxy recovery proves dead owner, restores route, and is idempotent',async()=>{
 const {store,state,lease,transport}=await fixture();const record=await lease.attach('run','127.0.0.1:41000');
 await store.put('proxy-leases',record.id,{...record,ownerPid:exitedPid()});
 const result=await AndroidProxyLease.recover(store,recoveryDevice,record.id,transport);
 assert.equal(result.state,'restored');assert.equal(state.proxy,':0');assert.equal(state.mapping,'');
 await AndroidProxyLease.recover(store,recoveryDevice,record.id,transport);assert.equal(state.removes,1);
});
test('proxy recovery refuses live, unknown, foreign, and wrong-device owners before transport',async()=>{
 const {store,lease}=await fixture();const record=await lease.attach('run','127.0.0.1:41000');
 let calls=0;const transport:ProxyTransport={adb:async()=>{calls++;throw Error('unexpected');},shell:async()=>{calls++;throw Error('unexpected');}};
 for(const patch of [{},{ownerPid:undefined},{ownerHost:'foreign-host'},{deviceId:'other'},{installed:'127.0.0.1:1'}]){
  await store.put('proxy-leases',record.id,{...record,...patch});
  await assert.rejects(AndroidProxyLease.recover(store,recoveryDevice,record.id,transport));
 }
 assert.equal(calls,0);
});
test('proxy recovery respects a new live device owner and preserves conflicting proxy',async()=>{
 const {store,state,lease,transport}=await fixture();const record=await lease.attach('run','127.0.0.1:41000');
 await store.put('proxy-leases',record.id,{...record,ownerPid:exitedPid()});
 const owner=new DeviceLock();await owner.acquire(store,recoveryDevice.id);
 try{await assert.rejects(AndroidProxyLease.recover(store,recoveryDevice,record.id,transport),/owned/);}finally{await owner.release();}
 assert.equal(state.proxy,record.installed);assert.equal(state.removes,0);
 state.proxy='192.0.2.1:8888';
 await assert.rejects(AndroidProxyLease.recover(store,recoveryDevice,record.id,transport),/ownership changed/);
 assert.equal(state.proxy,'192.0.2.1:8888');assert.equal(state.removes,0);
 assert.equal((await store.get<any>('proxy-leases',record.id)).state,'conflict');
});

test('proxy status distinguishes live, dead, legacy and restored leases without transport',async()=>{
 const {store,lease}=await fixture();const record=await lease.attach('run','127.0.0.1:41000');
 assert.equal((await proxyRecoveryStatus(store,'device'))[0]!.canRecover,false);
 await store.put('proxy-leases',record.id,{...record,ownerPid:exitedPid()});
 assert.equal((await proxyRecoveryStatus(store,'device'))[0]!.canRecover,true);
 assert.deepEqual(await proxyRecoveryStatus(store,'other'),[]);
 await store.put('proxy-leases',record.id,{...record,ownerPid:undefined});
 assert.equal((await proxyRecoveryStatus(store,'device'))[0]!.canRecover,false);
 await store.put('proxy-leases',record.id,{...record,state:'restored'});
 assert.deepEqual(await proxyRecoveryStatus(store,'device'),[]);
});
