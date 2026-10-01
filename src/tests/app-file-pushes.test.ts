import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,mkdir,rm,readFile,writeFile,lstat} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';import {createHash,randomUUID} from 'node:crypto';
import {AppFileSourceStore,AppFilePushLedger,validateAppFilePushOutcome} from '@vela/device/integration';
import {AppFilePushRequest,type AppFilePushOptions} from '@vela/device/protocol';
import {AppFileBudget,AppFileProcessOwner} from '../../packages/device/dist/app-files.js';
import {AppFilePushUnknownError} from '../../packages/device/dist/app-file-push-contract.js';
import {sendAppFilePush} from '../../packages/device/dist/app-file-push-transport.js';
import {harmonyUploadInput,harmonyForwardInventory} from '../../packages/device/dist/harmony-upload-input.js';
import {compileDeviceCommand} from '../../packages/device/dist/command.js';
const sha=(v:Buffer|string)=>createHash('sha256').update(v).digest('hex'),sourceId=()=> 'source_'+randomUUID().replaceAll('-',''),transferId=()=> 'transfer_'+randomUUID().replaceAll('-','');
const scope={deviceId:'controlled-ios-simulator',appId:'dev.vela.demo',platform:'ios' as const};
async function fixture(run:(root:string,store:AppFileSourceStore)=>Promise<void>){const root=await mkdtemp(path.join(os.tmpdir(),'vela-source-'));try{await run(root,new AppFileSourceStore(scope,root));}finally{await rm(root,{recursive:true,force:true});}}
test('source intake preserves contiguous binary chunks, exact retries, empty sources and sealed identity',()=>fixture(async(root,store)=>{
 const id=sourceId(),data=Buffer.from([0,255,13,10,128,65]),spec={sourceId:id,name:'二进制 ; literal.bin',bytes:String(data.length)};
 assert.equal((await store.begin(spec)).state,'receiving');await assert.rejects(store.begin({...spec,bytes:'9'}));
 await assert.rejects(store.write({sourceId:id,offset:'1',data:data.toString('base64'),sha256:sha(data)}));
 const chunk={sourceId:id,offset:'0',data:data.toString('base64'),sha256:sha(data)};await store.write(chunk);assert.equal((await store.write(chunk)).receivedBytes,spec.bytes);
 await assert.rejects(store.write({...chunk,data:Buffer.alloc(data.length).toString('base64'),sha256:sha(Buffer.alloc(data.length))}));
 const sealed=await store.seal(id);assert.equal(sealed.state,'sealed');assert.equal('sha256'in sealed&&sealed.sha256,sha(data));
 assert.equal((await new AppFileSourceStore(scope,root).status(id))!.state,'sealed');
 await writeFile(path.join(store.directory,id,'data'),Buffer.from('XXXXXX'));await assert.rejects(store.seal(id),/changed/);
 const empty=sourceId();await store.begin({sourceId:empty,name:'empty',bytes:'0'});const none=await store.seal(empty);assert.equal('sha256'in none&&none.sha256,sha(Buffer.alloc(0)));
 assert.equal((await store.remove(empty)).state,'removed');assert.equal((await store.remove(empty)).state,'removed');await assert.rejects(store.producer(empty,'0',sha(Buffer.alloc(0))));
}));
test('native host upload independently verifies 16MiB stdin, publishes exact bytes and refuses an existing target without reading source',()=>fixture(async(root,store)=>{
 const container=path.join(root,'app');await mkdir(container);const info=await lstat(container,{bigint:true}),identity=info.uid+':'+info.dev+':'+info.ino;
 const id=sourceId(),block=Buffer.from(Array.from({length:65536},(_,i)=>(i*37+251)%256)),hash=createHash('sha256');await store.begin({sourceId:id,name:'binary',bytes:'16777216'});
 for(let n=0;n<256;n++){hash.update(block);await store.write({sourceId:id,offset:String(n*block.length),data:block.toString('base64'),sha256:sha(block)});}const checksum=hash.digest('hex');await store.seal(id);
 const owner=new AppFileProcessOwner(),helper=path.resolve('bin/app-files/darwin-arm64/vela-app-files');
 const request={operation:'push-stream' as const,transferId:transferId().slice(9),sourceId:id,parentIdentity:identity,path:'二进制 ; literal.bin',bytes:'16777216',sha256:checksum,mode:'create' as const,publication:'atomic' as const,timeoutMs:10000};
 const budget=new AppFileBudget(15000),args=(r:typeof request)=>['--root',container,'--owner','owned_upload','--request-b64',Buffer.from(JSON.stringify(r)).toString('base64'),'--root-id',identity];
 try{const result=await sendAppFilePush(owner,budget,helper,args(request),request,{owner:'owned_upload',uid:Number(info.uid),localProcess:true},await store.producer(id,request.bytes,checksum));assert.equal(result.result.sha256,checksum);assert.equal(result.result.bytes,request.bytes);assert.equal(sha(await readFile(path.join(container,request.path))),checksum);owner.assertClosed();
  let reads=0;const refused={...request,transferId:transferId().slice(9)};await assert.rejects(sendAppFilePush(owner,budget,helper,args(refused),refused,{owner:'owned_upload',uid:Number(info.uid),localProcess:true},async()=>{reads++;}),/PUSH_ADMISSION_REJECTED/);assert.equal(reads,0);owner.assertClosed();
  const tcp={...request,transferId:transferId().slice(9),path:'tcp-source.bin'},channel=await harmonyUploadInput(tcp.transferId,await store.producer(id,request.bytes,checksum)),networkRequest={...tcp,inputPort:channel.localPort};
  try{const result=await sendAppFilePush(owner,budget,helper,args(networkRequest),networkRequest,{owner:'owned_upload',uid:Number(info.uid),localProcess:true},channel.produce);assert.equal(result.result.sourceIdentity,'tcp:'+id);assert.equal(sha(await readFile(path.join(container,tcp.path))),checksum);owner.assertClosed();}finally{await channel.close();}
 }finally{budget.close();}
}));
test('durable upload ledger preserves unknown, requires exact resource revocation and retains original result after cleanup',()=>fixture(async(root)=>{
 const request:AppFilePushOptions=AppFilePushRequest.parse({transferId:transferId(),operation:'push',sourceId:sourceId(),path:'cache/upload.bin',bytes:'0',sha256:sha(Buffer.alloc(0)),mode:'create',publication:'atomic',timeoutMs:5000}),binding={...scope,containerIdentity:'501:1:2',helperSha256:'a'.repeat(64),resourceId:'files_'+'b'.repeat(32),nativeOwner:'owned',uid:501},ledger=new AppFilePushLedger(scope,root),begun=await ledger.begin(request,binding,'501:1:3');assert.equal(begun.created,true);if(!begun.created)throw Error('missing fixture ownership');
 const unknown=await ledger.unknown(request.transferId,begun.ownerToken,'lost native completion');await assert.rejects(ledger.begin({...request,transferId:transferId()},binding,'501:1:3'));await assert.rejects(ledger.artifactsRemoved(request.transferId,unknown));
 await assert.rejects(ledger.acknowledge(request.transferId,true,async()=>{throw Error('gate still live');}));assert.equal((await ledger.outcome(request.transferId))!.acknowledgedAt,undefined);
 const ack=await ledger.acknowledge(request.transferId,true,async owner=>{assert.deepEqual(owner,binding);});assert.equal(ack.state,'unknown');assert.deepEqual((await ledger.pending()),[]);
 const removed=await ledger.artifactsRemoved(request.transferId,ack);assert.equal(removed.state,'unknown');assert.ok(removed.artifactsRemovedAt);assert.equal('endedAt'in removed&&removed.endedAt,'endedAt'in unknown&&unknown.endedAt);assert.deepEqual(await new AppFilePushLedger(scope,root).existing(request),removed);
 assert.throws(()=>validateAppFilePushOutcome({...unknown,artifactsRemovedAt:new Date().toISOString()},scope),/before settlement/);
 await assert.rejects(ledger.existing({...request,path:'cache/changed.bin'}));
}));
test('upload CLI requires explicit create or replace, publication and original transfer binding',async()=>{
 const args=['files','push','--session-id','session_upload','--transfer-id','transfer_'+'a'.repeat(32),'--source-id','source_'+'b'.repeat(32),'--path','cache/x','--bytes','0','--sha256',sha(Buffer.alloc(0)),'--mode','create','--publication','atomic','--timeout','5000'];
 assert.equal((await compileDeviceCommand(args)).method,'files_push');for(const option of ['--mode','--publication','--source-id','--transfer-id']){const missing=[...args],at=missing.indexOf(option);missing.splice(at,2);await assert.rejects(compileDeviceCommand(missing));}
 await assert.rejects(compileDeviceCommand([...args,'--source-file','/arbitrary']));
});
test('HDC forward inventory distinguishes exact reverse resources and refuses ambiguous output',()=>{
 assert.deepEqual(harmonyForwardInventory('[Empty]\r\n'),[]);assert.deepEqual(harmonyForwardInventory('127.0.0.1:5555    tcp:49189 tcp:49190    [Reverse]\n'),[{deviceId:'127.0.0.1:5555',from:'tcp:49189',to:'tcp:49190',direction:'Reverse'}]);assert.throws(()=>harmonyForwardInventory('[Fail] unavailable'));
});

test('network upload failure after admission wakes an unconnected producer instead of waiting for its deadline',async()=>{
 const owner=new AppFileProcessOwner(),budget=new AppFileBudget(3000),request={protocol:1 as const,operation:'push-stream' as const,transferId:transferId().slice(9),sourceId:sourceId(),path:'data.bin',bytes:'0',sha256:sha(Buffer.alloc(0)),mode:'create' as const,publication:'direct' as const,parentIdentity:'1:2:3',inputPort:32123,timeoutMs:2000};let readSource=false;
 const channel=await harmonyUploadInput(request.transferId,async()=>{readSource=true;});
 const script="console.log(JSON.stringify({protocol:1,owner:'owned_upload',uid:process.getuid(),pid:process.pid}));console.log(JSON.stringify({protocol:1,operation:'push-stream',path:'data.bin',dispatched:true}));console.log(JSON.stringify({protocol:1,error:'MUTATION_OUTCOME_UNKNOWN'}));process.exit(1);";
 try{const before=performance.now();await assert.rejects(sendAppFilePush(owner,budget,process.execPath,['-e',script],request,{owner:'owned_upload',uid:process.getuid!(),localProcess:true,networkInput:true},channel.produce),AppFilePushUnknownError);assert.ok(performance.now()-before<2000);assert.equal(readSource,false);owner.assertClosed();}finally{budget.close();await channel.close();}
});

test('Runtime routes source intake to the scoped host store without invoking complete pull or native IO',async()=>{
 const {runtimeFixture}=await import('./support/device-runtime-fixture.js'),{runtime,driver,session}=await runtimeFixture(1000);let pullCalls=0;(driver as any).pullFile=async()=>{pullCalls++;throw Error('wrong route');};const id=sourceId();
 try{for(const [method,input]of [['files_source_begin',{sourceId:id,name:'empty.bin',bytes:'0'}],['files_source_seal',{sourceId:id}],['files_source_status',{sourceId:id}],['files_source_remove',{sourceId:id}]] as const){const receipt=await runtime.execute(session.id,method+'-route',method,input);assert.equal(receipt.status,'completed',receipt.error??'source route failed');assert.equal(receipt.nativeCalls,0);assert.equal(receipt.dispatched,false);}assert.equal(pullCalls,0);await runtime.close(session.id);}finally{await runtime.shutdown();}
});
