import {AppFilePushRequest,AppFilePushResult,type AppFilePushOptions} from './app-file-upload-contract.js';
import {AppFilePushLedger} from './app-file-push-ledger.js';
import {AppFileSourceStore} from './app-file-sources.js';
import {NativeAppFilePushRejected,NativeAppFileStreamPushRequest,parseAppFilePushCleanup} from './app-file-push-contract.js';
import {sendAppFilePush} from './app-file-push-transport.js';
import {AppFilePullStore} from './app-file-pull-store.js';
import {AppFilePullRequest,type AppFilePullOptions} from './app-file-pull-contract.js';
import {receiveAppFilePull} from './app-file-pull-stream.js';
import {mkdir,open,rename,unlink,rmdir,lstat,readFile} from 'node:fs/promises';
import {readdirSync,readFileSync,lstatSync} from 'node:fs';
import {randomUUID,createHash} from 'node:crypto';import path from 'node:path';import os from 'node:os';import {z} from 'zod';
import type {Device} from './contracts.js';
import {AppFileBudget,AppFileProcessOwner,AppFileOwnershipError,verifiedAppFileAsset,parseAppFileGateFrames} from './app-files.js';
import {iosAppFileRoot} from './ios-app-files.js';
import {AppFileMutationRequest,AppFileMutationBinding,parseAppFileMutationFrames,NativeAppFileMutationRejected,strictAppFileJson,type AppFileMutationOptions,type AppFileMutationOwner} from './app-file-mutations.js';
import {AppFileMutationLedger,type AppFileMutationOutcome} from './app-file-mutation-ledger.js';
import {AppFileRevocations} from './app-file-revocations.js';
import {ActionRejectedError} from './errors.js';
const identity=z.string().regex(/^\d+:\d+:\d+$/),Record=z.object({version:z.literal(1),id:z.string().regex(/^files_[a-f0-9]{32}$/),deviceId:z.string().min(1),appId:z.string().min(1),hostPid:z.number().int().positive(),
 container:z.string().min(1),containerIdentity:identity,helperSha256:z.string().regex(/^[a-f0-9]{64}$/),helperBytes:z.number().int().positive(),uid:z.number().int().nonnegative(),
 directoryIdentity:identity.optional(),helperIdentity:identity.optional(),gateIdentity:identity.optional(),gateToken:z.string().regex(/^[a-f0-9]{32}$/),state:z.enum(['preparing','ready','running','revoking','cleanup'])}).strict().refine(value=>value.state==='preparing'||!!(value.directoryIdentity&&value.helperIdentity&&value.gateIdentity));
type Owned=z.infer<typeof Record>;
const inode=(info:Awaited<ReturnType<typeof lstat>>)=>info.uid+':'+info.dev+':'+info.ino,sha=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
/** Mutations alone prepare a private host tool/gate. No tool is installed in
 * the iOS App. Intent + revocation survives driver/host death; no PID guess. */
export class IosAppFileMutations {
 private pulling=false;private directory:string;private owned=new Set<string>();private revocations:AppFileRevocations;
 constructor(private device:Device,private host:AppFileProcessOwner,root=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'ios-files')){
  this.directory=path.join(root,sha(Buffer.from(device.id)));this.revocations=new AppFileRevocations(path.join(root,'revocations'));
 }
 private validate(appId:string){if(this.device.platform!=='ios'||this.device.kind!=='simulator'||process.platform!=='darwin'||process.arch!=='arm64'||!/^[a-f0-9-]{36}$/i.test(this.device.id)||!/^\w[\w.-]*$/.test(appId))throw new ActionRejectedError('iOS mutations require an explicit Apple Silicon simulator App');}
 private pullStore(appId:string){return new AppFilePullStore({deviceId:this.device.id,appId,platform:'ios'});}
 async pullOutcome(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).outcome(transferId);}
 async pendingPulls(appId:string){this.validate(appId);return this.pullStore(appId).pending();}
 async acknowledgePull(appId:string,transferId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.pullStore(appId).acknowledge(transferId,acceptUnknown,owner=>this.confirmMutationQuiescence(appId,owner));}
 async readPullChunk(appId:string,transferId:string,offset:string,maxBytes:number){this.validate(appId);return this.pullStore(appId).readChunk(transferId,offset,maxBytes);}
 async removePullArtifact(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).removeArtifact(transferId);}
 private ledger(appId:string){return new AppFileMutationLedger({deviceId:this.device.id,appId,platform:'ios'});}
 private paths(record:Owned){const root=path.join(this.directory,record.id);return{root,helper:path.join(root,'vela-app-files'),gate:path.join(root,'gate'),record:path.join(this.directory,record.id+'.json')};}
 private resource(record:Owned){return{deviceId:this.device.id,appId:record.appId,platform:'ios' as const,containerIdentity:record.containerIdentity,helperSha256:record.helperSha256,resourceId:record.id,uid:record.uid};}
 private records(){
  let names:string[];try{const info=lstatSync(this.directory);if(!info.isDirectory()||info.isSymbolicLink()||info.uid!==process.getuid?.()||(info.mode&0o077)!==0)throw Error('invalid directory');names=readdirSync(this.directory);}catch(error:any){if(error.code==='ENOENT')return[];throw new AppFileOwnershipError('iOS file resource inventory unavailable or not private and owned');}
  if(names.length>400||names.some(name=>!/^files_[a-f0-9]{32}(\.json)?$/.test(name)||!name.endsWith('.json')&&!names.includes(name+'.json')))throw new AppFileOwnershipError('iOS file resource inventory has unconfirmed artifacts');
  return names.filter(name=>name.endsWith('.json')).map(name=>{try{const file=path.join(this.directory,name),info=lstatSync(file);if(!info.isFile()||info.isSymbolicLink()||info.nlink!==1||info.size>4096||info.uid!==process.getuid?.()||(info.mode&0o077)!==0)throw Error('invalid record');const record=Record.parse(strictAppFileJson(readFileSync(file,'utf8')));if(record.deviceId!==this.device.id||name!==record.id+'.json')throw Error('wrong resource');return record;}catch{throw new AppFileOwnershipError('iOS durable file resource invalid; retain ownership');}});
 }
 private async save(record:Owned){
  const created=await mkdir(this.directory,{recursive:true,mode:0o700}),info=await lstat(this.directory);
  if(!info.isDirectory()||info.isSymbolicLink()||info.uid!==process.getuid?.()||(info.mode&0o077)!==0)throw new AppFileOwnershipError('iOS file resource directory is not private and owned');
  if(created){let current=path.dirname(this.directory),stop=path.dirname(created);for(;;){await this.sync(current);if(current===stop)break;current=path.dirname(current);}}
  const file=this.paths(record).record,temporary=file+'.'+randomUUID()+'.tmp',handle=await open(temporary,'wx',0o600);
  try{await handle.writeFile(JSON.stringify(Record.parse(record)));await handle.sync();}finally{await handle.close();}await rename(temporary,file);await this.sync(this.directory);
 }
 private async sync(directory:string){const handle=await open(directory,'r');try{await handle.sync();}finally{await handle.close();}}
 private assertNoPull(){if(this.pulling)throw new AppFileOwnershipError('Full pull consumer is still pending; resource ownership must be retained');}
 assertQuiescent(){this.assertNoPull();this.host.assertClosed();if(this.records().length)throw new AppFileOwnershipError('iOS mutation tool cleanup is unresolved; explicit cleanup must precede other operations');}
 private async confirmTool(record:Owned){
  const files=this.paths(record),directory=await lstat(files.root);if(!directory.isDirectory()||directory.isSymbolicLink()||inode(directory)!==record.directoryIdentity)throw new AppFileOwnershipError('iOS mutation tool directory changed');
  for(const [file,id] of [[files.helper,record.helperIdentity],[files.gate,record.gateIdentity]] as const){const info=await lstat(file);if(!info.isFile()||info.isSymbolicLink()||info.nlink!==1||inode(info)!==id)throw new AppFileOwnershipError('iOS mutation tool/gate changed');}
  const helper=await open(files.helper,'r');try{const info=await helper.stat();if(info.size!==record.helperBytes||inode(info)!==record.helperIdentity)throw new AppFileOwnershipError('iOS mutation helper size/identity changed');const hash=createHash('sha256'),buffer=Buffer.alloc(65536);let offset=0;while(offset<record.helperBytes){const {bytesRead}=await helper.read(buffer,0,Math.min(buffer.length,record.helperBytes-offset),offset);if(!bytesRead)throw new AppFileOwnershipError('iOS mutation helper became incomplete');hash.update(buffer.subarray(0,bytesRead));offset+=bytesRead;}const after=await helper.stat();if(after.size!==record.helperBytes||hash.digest('hex')!==record.helperSha256)throw new AppFileOwnershipError('iOS mutation helper bytes changed');}finally{await helper.close();}
 }
 private async control(record:Owned){
  this.host.assertClosed();await this.confirmTool(record);const files=this.paths(record),owner='files_'+randomUUID().replaceAll('-','');
  const captured=await this.host.capture(files.helper,['--revoke-gate',files.gate,'--gate-id',record.gateIdentity!,'--gate-token',record.gateToken,'--owner',owner],12000,4096);
  if(captured.code!==0||captured.signal||parseAppFileGateFrames(captured.raw,owner,record.uid,record.gateIdentity!,record.gateToken,'revoked')!==captured.pid)throw new AppFileOwnershipError('iOS native gate revocation is unconfirmed');
  await this.revocations.record(this.resource(record),record.gateIdentity!,record.gateToken,owner,captured.raw);
 }
 private async remove(record:Owned){
  this.host.assertClosed();if(record.state==='preparing'){
   // The durable ready barrier precedes every native launch. Preparing cannot
   // own a mutator; remove only entries whose exclusive creation was admitted.
   const files=this.paths(record);if(!record.directoryIdentity)throw new AppFileOwnershipError('iOS prelaunch directory identity is unconfirmed; inspect its durable intent');
   const directory=await lstat(files.root);if(!directory.isDirectory()||directory.isSymbolicLink()||inode(directory)!==record.directoryIdentity)throw new AppFileOwnershipError('iOS prelaunch directory changed');
   for(const [file,id] of [[files.helper,record.helperIdentity],[files.gate,record.gateIdentity]] as const){let info;try{info=await lstat(file);}catch(error:any){if(error.code!=='ENOENT')throw error;}if(info){if(!id||!info.isFile()||info.isSymbolicLink()||info.nlink!==1||inode(info)!==id)throw new AppFileOwnershipError('iOS prelaunch file identity is unconfirmed');await unlink(file);}}
   await rmdir(files.root);await unlink(files.record);await this.sync(this.directory);this.owned.delete(record.id);return;
  }
  if(record.state!=='cleanup'){record.state='revoking';await this.save(record);await this.control(record);record.state='cleanup';await this.save(record);}
  await this.revocations.confirm({...this.resource(record),nativeOwner:'cleanup'});
  const files=this.paths(record);let info;try{info=await lstat(files.root);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(info){if(!info.isDirectory()||info.isSymbolicLink()||inode(info)!==record.directoryIdentity)throw new AppFileOwnershipError('iOS cleanup directory changed');
   for(const [file,id] of [[files.helper,record.helperIdentity],[files.gate,record.gateIdentity]] as const){let entry;try{entry=await lstat(file);}catch(error:any){if(error.code!=='ENOENT')throw error;}if(entry){if(!entry.isFile()||entry.isSymbolicLink()||inode(entry)!==id||entry.nlink!==1)throw new AppFileOwnershipError('iOS cleanup file changed');await unlink(file);}}
   await rmdir(files.root);
  }
  try{await unlink(files.record);}catch(error:any){if(error.code!=='ENOENT')throw error;}await this.sync(this.directory);this.owned.delete(record.id);
 }
 private claim(record:Owned){if(!this.owned.has(record.id)){let dead=false;try{process.kill(record.hostPid,0);}catch(error:any){dead=error.code==='ESRCH';}if(!dead)throw new AppFileOwnershipError('Another iOS file resource owner is still live');this.owned.add(record.id);}}
 async close(){this.assertNoPull();this.host.assertClosed();for(const record of this.records()){this.claim(record);await this.remove(record);}}
 async mutationOutcome(appId:string,mutationId:string){this.validate(appId);return this.ledger(appId).outcome(mutationId);}
 async pendingMutations(appId:string){this.validate(appId);return this.ledger(appId).pending();}
 async acknowledgeMutation(appId:string,mutationId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.ledger(appId).acknowledge(mutationId,acceptUnknown,owner=>this.confirmMutationQuiescence(appId,owner));}
 private async confirmMutationQuiescence(appId:string,owner:AppFileMutationOwner){
  AppFileMutationBinding.parse(owner);if(owner.deviceId!==this.device.id||owner.appId!==appId||owner.platform!=='ios')throw new AppFileOwnershipError('iOS file resource belongs to another App/device');this.host.assertClosed();
  const record=this.records().find(value=>value.id===owner.resourceId);if(record){const resource=this.resource(record);if(Object.entries(resource).some(([key,value])=>(owner as any)[key]!==value))throw new AppFileOwnershipError('iOS file resource binding changed');this.claim(record);await this.remove(record);}await this.revocations.confirm(owner);
 }
 async pull(appId:string,input:AppFilePullOptions,signal?:AbortSignal){
  this.validate(appId);const request=AppFilePullRequest.parse(input),budget=new AppFileBudget(request.timeoutMs,signal);
  try{return await this.receivePull(appId,request,budget);}finally{budget.close();}
 }
 private async receivePull(appId:string,request:AppFilePullOptions,budget:AppFileBudget){
  const store=this.pullStore(appId),existing=await budget.read(()=>store.existing(request));if(existing)return existing;
  if((await budget.read(()=>this.pushLedger(appId).pending())).length||(await budget.read(()=>this.ledger(appId).pending())).length||(await budget.read(()=>store.pending())).length)throw new ActionRejectedError('Unresolved file outcome must be acknowledged before a new pull');this.assertQuiescent();
  const nativeOwner='files_'+randomUUID().replaceAll('-','');let record:Owned|undefined,started:Awaited<ReturnType<AppFilePullStore['begin']>>|undefined;
  this.pulling=true;try{
   const prepared=await this.prepareResource(appId,budget,true);record=prepared.record;const before=prepared.before,files=this.paths(record);
   started=await store.begin(request,{...this.resource(record),nativeOwner});if(!started.created){await this.remove(record);return started.outcome;}
   record.state='running';await this.save(record);budget.check();const {transferId,...nativeRequest}=request;
   const outcome=await store.receive(transferId,started.ownerToken,async sink=>{
    const captured=await budget.read((timeout,signal)=>this.host.stream(files.helper,['--root',before.container,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(600000,timeout))})).toString('base64'),'--root-id',before.identity,'--gate',files.gate,'--gate-id',record!.gateIdentity!,'--gate-token',record!.gateToken],timeout,
     (stdout,pid)=>receiveAppFilePull(stdout,request,{owner:nativeOwner,uid:record!.uid,pid},sink,signal),signal));return{completion:captured.value,exitCode:captured.code,exitSignal:captured.signal};
   },async binding=>{if(binding.resourceId!==record!.id||binding.nativeOwner!==nativeOwner)throw new AppFileOwnershipError('Pull resource binding changed');const after=await iosAppFileRoot(this.device,appId,budget,this.host);if(before.identity!==after.identity||before.container!==after.container)throw new AppFileOwnershipError('iOS App container changed during pull');budget.check();await this.remove(record!);budget.check();},()=>budget.check());
   if(outcome.state!=='completed')await this.remove(record);return outcome;
  }catch(error){
   let reason=String(error);if(record)try{await this.remove(record);}catch(cleanup){reason+='; original pull revocation unconfirmed: '+String(cleanup);}
   if(started?.created){const retained=await store.outcome(request.transferId);if(retained?.state==='intent')return store.unknown(request.transferId,started.ownerToken,reason);if(retained)return retained;}
   if(record&&this.owned.has(record.id))throw new AppFileOwnershipError(reason);throw error;
  }finally{this.pulling=false;}
 }
 private async prepareResource(appId:string,budget:AppFileBudget,transfer=false,push=false){
   const before=await iosAppFileRoot(this.device,appId,budget,this.host),asset=await verifiedAppFileAsset('darwin-arm64',budget,true,transfer||push?undefined:'mutation',transfer,push,push);
   const record:Owned={version:1,id:'files_'+randomUUID().replaceAll('-',''),deviceId:this.device.id,appId,hostPid:process.pid,container:before.container,containerIdentity:before.identity,helperSha256:asset.sha256,helperBytes:asset.bytes,uid:process.getuid!(),gateToken:randomUUID().replaceAll('-',''),state:'preparing'};
   await this.save(record);this.owned.add(record.id);try{const files=this.paths(record);await mkdir(files.root,{mode:0o700});record.directoryIdentity=inode(await lstat(files.root));await this.save(record);
   const helper=await open(files.helper,'wx',0o700);try{record.helperIdentity=inode(await helper.stat());await this.save(record);await helper.writeFile(await budget.read(()=>readFile(asset.file)));await helper.sync();}finally{await helper.close();}
   const gate=await open(files.gate,'wx',0o600);try{record.gateIdentity=inode(await gate.stat());await this.save(record);await gate.writeFile('vela-files-gate-v1 '+record.gateToken+' active\n');await gate.sync();}finally{await gate.close();}
   await this.sync(files.root);await this.confirmTool(record);record.state='ready';await this.save(record);budget.check();
   return{record,before};
   }catch(error){let reason=String(error);try{await this.remove(record);}catch(cleanup){reason+='; private file preparation cleanup unconfirmed: '+String(cleanup);}if(this.owned.has(record.id))throw new AppFileOwnershipError(reason);throw error;}
 }

 private pushLedger(appId:string){return new AppFilePushLedger({deviceId:this.device.id,appId,platform:'ios'});}
 async pushOutcome(appId:string,transferId:string){this.validate(appId);return this.pushLedger(appId).outcome(transferId);}
 async pendingPushes(appId:string){this.validate(appId);return this.pushLedger(appId).pending();}
 async acknowledgePush(appId:string,transferId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.pushLedger(appId).acknowledge(transferId,acceptUnknown,owner=>this.confirmMutationQuiescence(appId,owner));}
 async push(appId:string,input:AppFilePushOptions,signal?:AbortSignal){
  this.validate(appId);const request=AppFilePushRequest.parse(input),ledger=this.pushLedger(appId),budget=new AppFileBudget(request.timeoutMs,signal);
  try{const existing=await budget.read(()=>ledger.existing(request));if(existing){budget.close();return existing;}
   if((await budget.read(()=>this.ledger(appId).pending())).length||(await budget.read(()=>this.pullStore(appId).pending())).length)throw new ActionRejectedError('Unresolved file outcome must be acknowledged before upload');this.assertQuiescent();
  }catch(error){budget.close();throw error;}
  const nativeOwner='files_'+randomUUID().replaceAll('-','');let record:Owned|undefined,started:Awaited<ReturnType<AppFilePushLedger['begin']>>|undefined;
  this.pulling=true;try{
   const source=await new AppFileSourceStore({deviceId:this.device.id,appId,platform:'ios'}).producer(request.sourceId,request.bytes,request.sha256),prepared=await this.prepareResource(appId,budget,false,true);record=prepared.record;const before=prepared.before,files=this.paths(record);
   const parent=await budget.read(()=>lstat(path.join(before.container,path.posix.dirname(request.path)),{bigint:true}));if(!parent.isDirectory()||parent.isSymbolicLink())throw new ActionRejectedError('Upload parent must be an admitted ordinary directory');const parentIdentity=parent.uid+':'+parent.dev+':'+parent.ino;
   started=await ledger.begin(request,{...this.resource(record),nativeOwner},parentIdentity);if(!started.created){await this.remove(record);return started.outcome;}record.state='running';await this.save(record);budget.check();
   const nativeRequest=NativeAppFileStreamPushRequest.parse({...request,operation:'push-stream',transferId:request.transferId.slice(9),parentIdentity,timeoutMs:await budget.read(async timeout=>Math.max(100,Math.min(600000,timeout)))});
   let parsed:Awaited<ReturnType<typeof sendAppFilePush>>|undefined,refused:NativeAppFilePushRejected|undefined;
   try{parsed=await sendAppFilePush(this.host,budget,files.helper,['--root',before.container,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify(nativeRequest)).toString('base64'),'--root-id',before.identity,'--gate',files.gate,'--gate-id',record.gateIdentity!,'--gate-token',record.gateToken],nativeRequest,{owner:nativeOwner,uid:record.uid,localProcess:true},source);}catch(error){if(error instanceof NativeAppFilePushRejected)refused=error;else throw error;}
   const after=await iosAppFileRoot(this.device,appId,budget,this.host);if(before.container!==after.container||before.identity!==after.identity)throw new AppFileOwnershipError('Upload App container changed');budget.check();await this.remove(record);budget.check();
   return refused?await ledger.reject(request.transferId,started.ownerToken,refused.nativeCode):await ledger.complete(request.transferId,started.ownerToken,AppFilePushResult.parse(parsed!.result));
  }catch(error){let reason=String(error);if(record)try{await this.remove(record);}catch(cleanup){reason+='; upload resource revocation unconfirmed: '+String(cleanup);}if(started?.created)return ledger.unknown(request.transferId,started.ownerToken,reason);throw error;
  }finally{budget.close();this.pulling=false;}
 }

 async cleanupPush(appId:string,transferId:string){
  this.validate(appId);const ledger=this.pushLedger(appId),outcome=await ledger.outcome(transferId);if(!outcome)throw new ActionRejectedError('No retained upload exists');if(outcome.artifactsRemovedAt)return outcome;if(['intent','unknown'].includes(outcome.state)&&!outcome.acknowledgedAt)throw new ActionRejectedError('Explicit unknown acknowledgment must precede cleanup');this.assertQuiescent();await this.revocations.confirm(outcome.binding);
  const budget=new AppFileBudget(15000),nativeOwner='files_'+randomUUID().replaceAll('-','');let record:Owned|undefined;this.pulling=true;
  try{const prepared=await this.prepareResource(appId,budget,false,true);record=prepared.record;const before=prepared.before,files=this.paths(record);if(before.identity!==outcome.binding.containerIdentity)throw new AppFileOwnershipError('Original upload container changed');record.state='running';await this.save(record);
   const nativeRequest=NativeAppFileStreamPushRequest.parse({...outcome.request,operation:'push-stream',transferId:transferId.slice(9),parentIdentity:outcome.parentIdentity,timeoutMs:10000}),output=await budget.read((timeout,signal)=>this.host.capture(files.helper,['--root',before.container,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify({...nativeRequest,operation:'push-cleanup'})).toString('base64'),'--root-id',before.identity,'--gate',files.gate,'--gate-id',record!.gateIdentity!,'--gate-token',record!.gateToken],timeout,16384,signal));
   parseAppFilePushCleanup(output.raw,nativeRequest,{owner:nativeOwner,uid:record.uid,pid:output.pid},{code:output.code,signal:output.signal});const after=await iosAppFileRoot(this.device,appId,budget,this.host);if(after.container!==before.container||after.identity!==before.identity)throw new AppFileOwnershipError('Upload cleanup container changed');budget.check();await this.remove(record);budget.check();record=undefined;return ledger.artifactsRemoved(transferId,outcome);
  }finally{try{if(record)await this.remove(record);}finally{budget.close();this.pulling=false;}}
 }
 async mutate(appId:string,input:AppFileMutationOptions,signal?:AbortSignal):Promise<AppFileMutationOutcome>{
  this.validate(appId);const request=AppFileMutationRequest.parse(input),ledger=this.ledger(appId),existing=await ledger.existing(request);if(existing)return existing;if((await this.pushLedger(appId).pending()).length||(await this.pullStore(appId).pending()).length)throw new ActionRejectedError('Unresolved pull must be acknowledged before a new file mutation');this.assertQuiescent();
  const budget=new AppFileBudget(request.timeoutMs,signal),nativeOwner='files_'+randomUUID().replaceAll('-','');let record:Owned|undefined,started:Awaited<ReturnType<AppFileMutationLedger['begin']>>|undefined;
  try{
   const prepared=await this.prepareResource(appId,budget);record=prepared.record;const before=prepared.before,files=this.paths(record);
   started=await ledger.begin(request,{...this.resource(record),nativeOwner});if(!started.created){await this.remove(record);return started.outcome;}
   record.state='running';await this.save(record);budget.check();const {mutationId,...nativeRequest}=request;
   const captured=await budget.read((timeout,signal)=>this.host.capture(files.helper,['--root',before.container,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',before.identity,'--gate',files.gate,'--gate-id',record!.gateIdentity!,'--gate-token',record!.gateToken],timeout,16384,signal));
   if(captured.signal)throw new AppFileOwnershipError('iOS mutation process was interrupted');let parsed:ReturnType<typeof parseAppFileMutationFrames>|undefined,refused:NativeAppFileMutationRejected|undefined;
   try{parsed=parseAppFileMutationFrames(captured.raw,nativeOwner,record.uid,request,captured.pid);}catch(error){if(error instanceof NativeAppFileMutationRejected)refused=error;else throw error;}
   if(!refused&&captured.code!==0)throw new AppFileOwnershipError('iOS mutation did not exit normally');
   const after=await iosAppFileRoot(this.device,appId,budget,this.host);if(before.identity!==after.identity||before.container!==after.container)throw new AppFileOwnershipError('iOS App container changed during mutation');budget.check();await this.remove(record);budget.check();
   return refused?await ledger.reject(request.mutationId,started.ownerToken,refused.nativeCode):await ledger.complete(request.mutationId,started.ownerToken,parsed!.result);
  }catch(error){
   let reason=String(error);if(record)try{await this.remove(record);}catch(cleanup){reason+='; local revocation/cleanup unconfirmed: '+String(cleanup);}
   if(started?.created)return ledger.unknown(request.mutationId,started.ownerToken,reason);
   if(record&&this.owned.has(record.id))throw new AppFileOwnershipError(reason);throw error;
  }finally{budget.close();}
 }
}
