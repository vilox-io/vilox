import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { AndroidProxyLease, type ProxyTransport } from '../proxy-lease.js';
import { Store } from '../store.js';

async function fixture(){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-proxy-')));await store.init();
  const state={proxy:':0',mapping:'tcp:38001 tcp:41000',removes:0};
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
      if(args[1]==='--remove'){state.removes++;state.mapping='';}
      return Buffer.alloc(0);
    },
  };
  const lease=new AndroidProxyLease(store,{id:'device',name:'test',platform:'android',kind:'physical',status:'device'},transport);
  return{store,state,lease};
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
