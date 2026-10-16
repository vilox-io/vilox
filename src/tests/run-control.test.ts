import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {LocalDriverOwnership,type Driver} from '@vilox/device/integration';
import {Store} from '../store.js';
test('Run state remains a synchronous fact and diagnostics remain readable during retained cleanup',async()=>{
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-run-state-')),store=new Store(directory);await store.init();const state:any={state:'stopped',sessionId:'session_fixture',nativeQuiescent:false};let historyReads=0;
 const raw:Driver={device:{id:'phone',name:'Phone',kind:'physical',platform:'android',status:'device'},runStatus:()=>state,runHistory:async()=>{historyReads++;return state;},launch:async()=>{},observe:async()=>{throw Error('No UI sampling');},act:async()=>{throw Error('No input');},createRecording:()=>{throw Error('No recording');},close:async()=>{throw Error('Native work still pending');}};
 try{const driver=new LocalDriverOwnership({store,sessionId:'session_fixture',deviceId:'phone'},'android').bind(raw);assert.equal(driver.runStatus!(),state);assert.equal(JSON.stringify(driver.runStatus!()),JSON.stringify(state));await assert.rejects(driver.close!());assert.equal(await driver.runHistory!(),state);assert.equal(historyReads,1);raw.close=async()=>{};await driver.close!();}finally{store.close();await rm(directory,{recursive:true,force:true});}
});
