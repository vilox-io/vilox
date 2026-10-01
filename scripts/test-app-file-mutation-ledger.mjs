import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,rm,readFile,writeFile,symlink,link,chmod} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';import {pathToFileURL} from 'node:url';import {spawn} from 'node:child_process';import {randomUUID} from 'node:crypto';
const base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(import.meta.dirname,'../packages/device/dist'));
const load=name=>import(pathToFileURL(path.join(base,name+'.js')).href);
const {AppFileMutationRequest,parseAppFileMutationFrames,AppFileMutationUnknownError,NativeAppFileMutationRejected,strictAppFileJson}=await load('app-file-mutations');
const {AppFileMutationLedger,AppFileMutationPendingError,AppFileMutationLedgerError}=await load('app-file-mutation-ledger');
const id=()=> 'mutation_'+randomUUID().replaceAll('-',''),scope={deviceId:'fixture-simulator',appId:'dev.vela.demo',platform:'android'};
const binding={...scope,containerIdentity:'10195:1:2',helperSha256:'a'.repeat(64),resourceId:'files_'+'b'.repeat(32),nativeOwner:'files_owner',uid:10195};
const request=(patch={})=>({mutationId:id(),operation:'mkdir',path:'cache/owned',parents:false,timeoutMs:5000,...patch});
const result=r=>({protocol:1,operation:r.operation,path:r.path,atomic:false,completed:true,...(r.operation==='mkdir'?{parents:r.parents}:{recursive:r.recursive})});
async function fixture(run){const root=await mkdtemp(path.join(os.tmpdir(),'vela-mutation-ledger-'));try{await run(new AppFileMutationLedger(scope,root),root);}finally{await rm(root,{recursive:true,force:true});}}
const first={protocol:1,owner:'files_owner',uid:10195,pid:12345},frames=(r,end=result(r))=>Buffer.from([first,{protocol:1,operation:r.operation,path:r.path,dispatched:true},end].map(JSON.stringify).join('\n')+'\n');

test('mutations require explicit budget/mode, safe path and separate readonly contract',async()=>{
 const {AppFileRequest}=await load('app-files-contract');const r=request();assert.equal(AppFileMutationRequest.safeParse(r).success,true);assert.equal(AppFileRequest.safeParse(r).success,false);
 for(const patch of [{path:'.'},{path:'../outside'},{path:'cache/../outside'},{path:'x\ud800'},{path:'/absolute'},{parents:undefined},{parents:'false'},{timeoutMs:undefined},{timeoutMs:10001},{maxBytes:10},{recursive:false},{mutationId:'request_wrong'}])assert.equal(AppFileMutationRequest.safeParse({...r,...patch}).success,false,JSON.stringify(patch));
 assert.equal(AppFileMutationRequest.safeParse(request({operation:'remove',parents:undefined,recursive:true})).success,false,'undefined extra field still forbidden');
 const {parents,...remove}=request({operation:'remove',recursive:false});assert.equal(AppFileMutationRequest.safeParse(remove).success,true);
});

test('native completions bind owner, UID, PID, operation, path and explicit options',()=>{
 const r=request();assert.deepEqual(parseAppFileMutationFrames(frames(r),'files_owner',10195,r,12345),{pid:12345,result:result(r)});
 for(const raw of [Buffer.from(''),Buffer.from([255]),Buffer.from(frames(r).toString().slice(0,-1)),frames(r,{...result(r),parents:true}),frames(r,{...result(r),path:'foreign'}),frames(r,{...result(r),operation:'remove'}),frames(r,{...result(r),atomic:true}),frames(r,{protocol:1,error:'MUTATION_OUTCOME_UNKNOWN'}),Buffer.concat([frames(r),Buffer.from('{}\n')]),Buffer.from(frames(r).toString().replace('"completed":true','"completed":false,"completed":true'))])assert.throws(()=>parseAppFileMutationFrames(raw,'files_owner',10195,r),AppFileMutationUnknownError);
 for(const [owner,uid,pid] of [['other',10195,12345],['files_owner',10194,12345],['files_owner',10195,12346]])assert.throws(()=>parseAppFileMutationFrames(frames(r),owner,uid,r,pid),AppFileMutationUnknownError);
});

test('only strict two-frame native refusals are predispatch rejected',()=>{
 const r=request();for(const code of ['INVALID_REQUEST','PROTECTED_TOOL_PATH','PROTECTION_UNAVAILABLE','GATE_REVOKED'])assert.throws(()=>parseAppFileMutationFrames(Buffer.from(JSON.stringify(first)+'\n'+JSON.stringify({protocol:1,error:code})+'\n'),'files_owner',10195,r),e=>e instanceof NativeAppFileMutationRejected&&e.dispatched===false&&e.nativeCode===code);
 for(const end of [{protocol:1,error:'MUTATION_OUTCOME_UNKNOWN'},{protocol:1,error:'PROTECTED_TOOL_PATH',dispatched:true},{protocol:1,error:'unrecognized'}])assert.throws(()=>parseAppFileMutationFrames(Buffer.from(JSON.stringify(first)+'\n'+JSON.stringify(end)+'\n'),'files_owner',10195,r),AppFileMutationUnknownError);
});

test('duplicate and escaped duplicate receipt keys are rejected at every depth',()=>{
 for(const text of ['{"a":1,"a":2}','{"request":{"state":"intent","st\\u0061te":"completed"}}','[{"x":false,"x":true}]'])assert.throws(()=>strictAppFileJson(text));
 assert.deepEqual(strictAppFileJson(' {"path":"目录 ; $(literal)","entries":[{"value":null},true,1e2]} '),{path:'目录 ; $(literal)',entries:[{value:null},true,100]});
});

test('completed receipts deduplicate without replay and retain original binding after reconnect',()=>fixture(async(ledger,root)=>{
 const r=request(),start=await ledger.begin(r,binding);assert.equal(start.created,true);assert.equal((await readFile(path.join(ledger.directory,r.mutationId+'.json'),'utf8')).includes('intent'),true);
 const completed=await ledger.complete(r.mutationId,start.ownerToken,result(r));assert.equal(completed.state,'completed');assert.equal('ownerToken' in completed,false);assert.equal('hostPid' in completed,false);
 const reconnect=new AppFileMutationLedger(scope,root),repeat=await reconnect.begin({...r}, {...binding,containerIdentity:'10195:1:3',resourceId:'files_'+'c'.repeat(32)});assert.equal(repeat.created,false);assert.deepEqual(repeat.outcome,completed);
 assert.deepEqual(await reconnect.pending(),[]);await assert.rejects(reconnect.begin({...r,parents:true},binding),AppFileMutationPendingError);
 await assert.rejects(reconnect.acknowledge(r.mutationId,true,async()=>{}),AppFileMutationPendingError);
}));

test('unknown outcomes block new mutations until explicit quiescent acknowledgment, retain original outcome',()=>fixture(async(ledger,root)=>{
 const r=request(),started=await ledger.begin(r,binding);await ledger.unknown(r.mutationId,started.ownerToken,'transport disconnected after possible dispatch');const saved=JSON.parse(await readFile(path.join(ledger.directory,r.mutationId+'.json'),'utf8'));
 const reconnect=new AppFileMutationLedger(scope,root);assert.equal((await reconnect.pending())[0].state,'unknown');await assert.rejects(reconnect.begin(request(),binding),AppFileMutationPendingError);
 let calls=0;await assert.rejects(reconnect.acknowledge(r.mutationId,false,async()=>{calls++;}),AppFileMutationPendingError);assert.equal(calls,0);
 await assert.rejects(reconnect.acknowledge(r.mutationId,true,async owner=>{calls++;assert.deepEqual(owner,binding);throw Error('remote revocation unconfirmed');}),/remote revocation/);assert.equal((await reconnect.pending()).length,1);
 const ack=await reconnect.acknowledge(r.mutationId,true,async owner=>{calls++;assert.deepEqual(owner,binding);});assert.equal(ack.state,'unknown');assert.equal(ack.reason,saved.reason);assert.ok(ack.acknowledgedAt);assert.deepEqual(await reconnect.pending(),[]);
 assert.deepEqual(await reconnect.acknowledge(r.mutationId,true,async()=>{throw Error('must not replay ack');}),ack);
 const after=JSON.parse(await readFile(path.join(ledger.directory,r.mutationId+'.json'),'utf8'));const {acknowledgedAt,...original}=after;assert.deepEqual(original,saved);
 assert.equal((await reconnect.begin(r,binding)).created,false);const next=await reconnect.begin(request(),binding);assert.equal(next.created,true);
}));

test('actual host SIGKILL leaves durable intent unresolved and never authorizes dispatch by PID absence',()=>fixture(async(ledger,root)=>{
 const r=request(),module=pathToFileURL(path.join(base,'app-file-mutation-ledger.js')).href;
 const script=`import {AppFileMutationLedger} from ${JSON.stringify(module)};const ledger=new AppFileMutationLedger(${JSON.stringify(scope)},${JSON.stringify(root)});await ledger.begin(${JSON.stringify(r)},${JSON.stringify(binding)});console.log('persisted');setInterval(()=>{},1000);`;
 const child=spawn(process.execPath,['--input-type=module','-e',script],{stdio:['ignore','pipe','pipe']});let stderr='';child.stderr.on('data',b=>stderr+=b);const exited=new Promise(resolve=>child.once('close',(code,signal)=>resolve({code,signal})));
 try{await new Promise((resolve,reject)=>{let text='';child.stdout.on('data',part=>{text+=part;if(text.includes('persisted\n'))resolve();});child.once('error',reject);child.once('close',()=>reject(Error('worker exited before durable intent: '+stderr)));});child.kill('SIGKILL');assert.equal((await exited).signal,'SIGKILL');
 const pending=await ledger.pending();assert.equal(pending.length,1);assert.equal(pending[0].state,'intent');assert.equal((await ledger.begin(r,binding)).created,false);await assert.rejects(ledger.begin(request(),binding),AppFileMutationPendingError);
 const ack=await ledger.acknowledge(r.mutationId,true,async owner=>assert.deepEqual(owner,binding));assert.equal(ack.state,'intent');assert.ok(ack.acknowledgedAt);assert.equal((await ledger.begin(r,binding)).created,false);
 }finally{child.kill('SIGKILL');await exited;}
}));

test('intent/terminal owner cannot be silently changed or finalized after acknowledgment',()=>fixture(async ledger=>{
 const r=request(),start=await ledger.begin(r,binding);await assert.rejects(ledger.complete(r.mutationId,'wrong',result(r)),AppFileMutationLedgerError);await assert.rejects(ledger.complete(r.mutationId,start.ownerToken,{...result(r),parents:true}));assert.equal((await ledger.pending())[0].state,'intent');
 await ledger.acknowledge(r.mutationId,true,async()=>{});await assert.rejects(ledger.complete(r.mutationId,start.ownerToken,result(r)),AppFileMutationLedgerError);
}));

test('a validated predispatch refusal does not block a fresh mutation',()=>fixture(async ledger=>{
 const r=request(),start=await ledger.begin(r,binding);const rejected=await ledger.reject(r.mutationId,start.ownerToken,'PROTECTED_TOOL_PATH');assert.equal(rejected.state,'rejected');assert.deepEqual(await ledger.pending(),[]);assert.equal((await ledger.begin(r,binding)).created,false);assert.equal((await ledger.begin(request(),binding)).created,true);
}));

test('new concurrent intents serialize and different App scopes retain independent outcomes',()=>fixture(async(ledger,root)=>{
 const starts=await Promise.allSettled([ledger.begin(request(),binding),ledger.begin(request(),binding)]);assert.equal(starts.filter(v=>v.status==='fulfilled').length,1);assert.equal(starts.filter(v=>v.status==='rejected'&&v.reason instanceof AppFileMutationPendingError).length,1);
 const other={...scope,appId:'dev.vela.other'},otherLedger=new AppFileMutationLedger(other,root);assert.equal((await otherLedger.begin(request(),{...binding,...other})).created,true);
}));

test('malformed, duplicate, foreign and interrupted durable receipts retain uncertainty without acknowledgment',()=>fixture(async ledger=>{
 const r=request(),start=await ledger.begin(r,binding),file=path.join(ledger.directory,r.mutationId+'.json'),original=await readFile(file,'utf8');let callbacks=0;
 for(const data of ['{',original.replace('"state":"intent"','"state":"unknown","state":"intent"'),JSON.stringify({...JSON.parse(original),binding:{...binding,appId:'foreign'}}),JSON.stringify({...JSON.parse(original),requestHash:'0'.repeat(64)})]){
  await writeFile(file,data);await assert.rejects(ledger.pending(),AppFileMutationLedgerError);await assert.rejects(ledger.acknowledge(r.mutationId,true,async()=>{callbacks++;}),AppFileMutationLedgerError);
 }
 assert.equal(callbacks,0);await writeFile(file,original);const temporary=file+'.interrupted.tmp';await writeFile(temporary,'partial');await assert.rejects(ledger.pending(),AppFileMutationLedgerError);await rm(temporary);assert.equal((await ledger.pending()).length,1);
}));

test('symlink, hardlink and broad permissions cannot substitute a durable receipt',()=>fixture(async ledger=>{
 const r=request();await ledger.begin(r,binding);const file=path.join(ledger.directory,r.mutationId+'.json'),original=await readFile(file);await rm(file);const external=path.join(path.dirname(ledger.directory),'external.json');await writeFile(external,original,{mode:0o600});await symlink(external,file);await assert.rejects(ledger.pending(),AppFileMutationLedgerError);await rm(file);await link(external,file);await assert.rejects(ledger.pending(),AppFileMutationLedgerError);await rm(file);await writeFile(file,original,{mode:0o644});await assert.rejects(ledger.pending(),AppFileMutationLedgerError);await chmod(file,0o600);assert.equal((await ledger.pending()).length,1);
}));
