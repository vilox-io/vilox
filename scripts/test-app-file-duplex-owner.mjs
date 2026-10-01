import test from 'node:test';import assert from 'node:assert/strict';import path from 'node:path';import {pathToFileURL} from 'node:url';
import {Readable} from 'node:stream';import {pipeline} from 'node:stream/promises';import {createHash} from 'node:crypto';
import {mkdtemp,mkdir,readFile,writeFile,copyFile,rm} from 'node:fs/promises';import os from 'node:os';
const base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(import.meta.dirname,'../packages/device/dist'));
const {AppFileProcessOwner,AppFileOwnershipError,AppFileCancelledError,AppFileBudget,verifiedAppFileAsset}=await import(pathToFileURL(path.join(base,'app-files.js')).href);
const receiver="const {createHash}=require('node:crypto');(async()=>{let bytes=0n;const hash=createHash('sha256');for await(const chunk of process.stdin){bytes+=BigInt(chunk.length);hash.update(chunk);}process.stdout.write(JSON.stringify({bytes:String(bytes),sha256:hash.digest('hex')})+'\\n');})().catch(()=>process.exit(1));";
const consume=async stdout=>{const parts=[];let bytes=0;for await(const part of stdout){bytes+=part.length;assert.ok(bytes<=1024);parts.push(part);}return Buffer.concat(parts).toString('utf8');};
const block=Buffer.from(Array.from({length:65536},(_,n)=>(n*17+251)%256));
function supply(count,observer){return async(stdin,_pid,signal)=>{async function* source(){for(let n=0;n<count;n++){signal.throwIfAborted();observer?.(n);yield block;}}await pipeline(Readable.from(source(),{objectMode:false,highWaterMark:65536}),stdin,{signal});};}

test('duplex streams exact binary and empty stdin with backpressure and normal exit',async()=>{
 for(const count of [256,0]){
  const owner=new AppFileProcessOwner(),hash=createHash('sha256');for(let n=0;n<count;n++)hash.update(block);
  const captured=await owner.duplex(process.execPath,['-e',receiver],5000,supply(count),consume);
  assert.equal(captured.code,0);assert.equal(captured.signal,null);assert.deepEqual(JSON.parse(captured.value),{bytes:String(count*block.length),sha256:hash.digest('hex')});owner.assertClosed();
 }
});
test('duplex source failure terminates output and waits for input settlement',async()=>{
 const owner=new AppFileProcessOwner();let producerSettled=false;
 const produce=async(stdin,_pid,signal)=>{try{async function* source(){yield block;throw Error('fixture source failure');}await pipeline(Readable.from(source()),stdin,{signal});}finally{producerSettled=true;}};
 await assert.rejects(owner.duplex(process.execPath,['-e',receiver],5000,produce,consume),/fixture source failure/);assert.equal(producerSettled,true);owner.assertClosed();
});
test('duplex cancellation drains a real blocked input writer before releasing ownership',async()=>{
 const owner=new AppFileProcessOwner(),controller=new AbortController();let ready;const entered=new Promise(resolve=>{ready=resolve;});let producerSettled=false;
 const produce=async(...args)=>{try{await supply(1024)(...args);}finally{producerSettled=true;}};
 const running=owner.duplex(process.execPath,['-e',"process.stdin.pause();process.stdout.write('ready\\n');setInterval(()=>{},1000);"],5000,produce,async stdout=>{for await(const part of stdout)if(part.toString().includes('ready'))ready();},controller.signal);
 const rejected=assert.rejects(running,AppFileCancelledError);await entered;assert.throws(()=>owner.assertClosed(),AppFileOwnershipError);controller.abort();await rejected;assert.equal(producerSettled,true);owner.assertClosed();
});
test('duplex retains a held producer after confirmed process-group exit and cancellation',async()=>{
 const owner=new AppFileProcessOwner(),controller=new AbortController();let ready,release,pid;const eof=new Promise(resolve=>{ready=resolve;}),held=new Promise(resolve=>{release=resolve;});let settled=false;
 const running=owner.duplex(process.execPath,['-e',"process.stdout.write('finished\\n');process.exit(0);"],5000,async(_stdin,childPid,signal)=>{pid=childPid;await held;signal.throwIfAborted();},async stdout=>{const result=await consume(stdout);ready();return result;},controller.signal);
 const rejected=assert.rejects(running,AppFileCancelledError).then(()=>{settled=true;});
 try{
  await eof;assert.ok(pid>0);
  // EOF is not process-group exit. Wait for authoritative ESRCH rather than
  // treating a live/zombie group or EPERM as a confirmed cancellation target.
  const until=performance.now()+1000;let gone=false;
  while(performance.now()<until){try{process.kill(-pid,0);}catch(error){if(error.code==='ESRCH'){gone=true;break;}if(error.code!=='EPERM')throw error;}await new Promise(resolve=>setTimeout(resolve,1));}
  assert.equal(gone,true);controller.abort();await new Promise(resolve=>setImmediate(resolve));assert.equal(settled,false);assert.throws(()=>owner.assertClosed(),AppFileOwnershipError);
 }finally{controller.abort();release();await rejected;owner.assertClosed();}
});
test('duplex output rejection aborts the simultaneous input producer',async()=>{
 const owner=new AppFileProcessOwner();let producerSettled=false;
 const produce=async(...args)=>{try{await supply(1024)(...args);}finally{producerSettled=true;}};
 await assert.rejects(owner.duplex(process.execPath,['-e',receiver],5000,produce,async()=>{throw Error('fixture output refusal');}),/fixture output refusal/);assert.equal(producerSettled,true);owner.assertClosed();
});
test('duplex never accepts native success text after a broken input pipe',async()=>{
 const owner=new AppFileProcessOwner();await assert.rejects(owner.duplex(process.execPath,['-e',"process.stdout.write('completed\\n');process.exit(0);"],5000,supply(1024),consume));owner.assertClosed();
});
test('duplex launch failure aborts an input producer waiting for cancellation',async()=>{
 const owner=new AppFileProcessOwner();let producerSettled=false;
 const produce=async(_stdin,_pid,signal)=>{try{if(!signal.aborted)await new Promise(resolve=>signal.addEventListener('abort',resolve,{once:true}));signal.throwIfAborted();}finally{producerSettled=true;}};
 await assert.rejects(owner.duplex(path.join(base,'absent-native-fixture'),[],5000,produce,consume),/无法启动/);assert.equal(producerSettled,true);owner.assertClosed();
});
test('duplex deadline aborts a real blocked input pipe without reporting partial success',async()=>{
 const owner=new AppFileProcessOwner();let producerSettled=false;
 const produce=async(...args)=>{try{await supply(1024)(...args);}finally{producerSettled=true;}};
 await assert.rejects(owner.duplex(process.execPath,['-e',"process.stdin.pause();setInterval(()=>{},1000);"],250,produce,consume),/超过预算/);assert.equal(producerSettled,true);owner.assertClosed();
});
test('push asset admission requires the new protected protocol without blocking legacy readonly use',async()=>{
 assert.ok(process.env.VELA_DEVICE_ASSETS);const originalRoot=process.env.VELA_DEVICE_ASSETS,fixture=await mkdtemp(path.join(os.tmpdir(),'vela-push-asset-')),budget=new AppFileBudget(5000);
 try{
  const asset=await verifiedAppFileAsset('darwin-arm64',budget,true,undefined,false,true),manifest=JSON.parse(await readFile(path.join(originalRoot,'app-files/manifest.json'),'utf8'));
  assert.equal(manifest.pushProtectionProtocol,1);const root=path.join(fixture,'app-files');await mkdir(path.join(root,'darwin-arm64'),{recursive:true,mode:0o700});await copyFile(asset.file,path.join(root,manifest.targets['darwin-arm64'].file));process.env.VELA_DEVICE_ASSETS=fixture;
  for(const value of [undefined,2]){const legacy={...manifest,pushProtectionProtocol:value};await writeFile(path.join(root,'manifest.json'),JSON.stringify(legacy));await assert.rejects(verifiedAppFileAsset('darwin-arm64',budget,true,undefined,false,true),/Protected App file push protocol/);assert.equal((await verifiedAppFileAsset('darwin-arm64',budget,true)).sha256,asset.sha256);}
 }finally{process.env.VELA_DEVICE_ASSETS=originalRoot;budget.close();await rm(fixture,{recursive:true,force:true});}
});
