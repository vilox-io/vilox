import {AppFilePushRequest,AppFilePushResult,type AppFilePushOptions} from './app-file-upload-contract.js';
import {AppFilePushLedger} from './app-file-push-ledger.js';
import {AppFileSourceStore} from './app-file-sources.js';
import {NativeAppFilePushRejected,NativeAppFileStreamPushRequest,parseAppFilePushCleanup} from './app-file-push-contract.js';
import {sendAppFilePush} from './app-file-push-transport.js';
import {AppFilePullStore} from './app-file-pull-store.js';
import {AppFilePullRequest,type AppFilePullOptions} from './app-file-pull-contract.js';
import {receiveAppFilePull} from './app-file-pull-stream.js';
import {AppFileRevocations} from './app-file-revocations.js';
import {AppFileMutationLedger,type AppFileMutationOutcome} from './app-file-mutation-ledger.js';
import {AppFileMutationRequest,parseAppFileMutationFrames,NativeAppFileMutationRejected,type AppFileMutationOptions,type AppFileMutationOwner} from './app-file-mutations.js';
import {mkdir,open,rename,unlink} from 'node:fs/promises';
import {readdirSync,readFileSync,lstatSync} from 'node:fs';
import {randomUUID} from 'node:crypto';
import os from 'node:os';import path from 'node:path';import {z} from 'zod';
import type {Device} from './contracts.js';
import {ActionRejectedError} from './errors.js';
import {AppFileRequest,AppFilePreparationOptions,AppFilePreparation,AppFileRelease,type AppFileOptions} from './app-files-contract.js';
import {AppFileBudget,AppFileProcessOwner,AppFileOwnershipError,parseAppFileFrames,parseAppFileGateFrames,validateAppFileCapture,verifiedAppFileAsset} from './app-files.js';
import {bytesHash} from './identity.js';

const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'";
const identity=z.string().regex(/^\d+:\d+:\d+$/),app=z.string().regex(/^[A-Za-z0-9_.]+$/);
const Ownership=z.object({version:z.literal(1),id:z.string().regex(/^files_[a-f0-9]{32}$/),serial:z.string().min(1),pid:z.number().int().positive(),appId:app,
 user:z.string().regex(/^\d+$/),uid:z.number().int().positive(),rootIdentity:identity,sha256:z.string().regex(/^[a-f0-9]{64}$/),gateToken:z.string().regex(/^[a-f0-9]{32}$/),
 cacheIdentity:identity,toolDirectoryIdentity:identity.optional(),helperIdentity:identity.optional(),gateIdentity:identity.optional(),state:z.enum(['preparing','ready','reading','revoking','revoked','cleanup'])}).strict()
 .refine(value=>value.state==='preparing'||!!(value.toolDirectoryIdentity&&value.helperIdentity&&value.gateIdentity));
type OwnedFiles=z.infer<typeof Ownership>;
const directory=(record:OwnedFiles)=>'code_cache/vela-'+record.id;
const staging=(record:OwnedFiles)=>'/data/local/tmp/vela-'+record.id;

/** Explicit, durable tool lifecycle. Readonly calls never stage files into the App.
 * A pre-frame timeout revokes the gate, which also refuses future delayed launches.
 * An uncertain preparation has no such barrier and is retained for inspection.
 */
export class AndroidAppFiles {
 private pulling=false;private host=new AppFileProcessOwner();private owned=new Set<string>();private recordDirectory:string;private revocations:AppFileRevocations;
 constructor(private device:Device,private adb:()=>Promise<string>,root=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'android-files')){
  this.recordDirectory=path.join(root,bytesHash(Buffer.from(device.id)));this.revocations=new AppFileRevocations(path.join(root,'revocations'));
 }
 private records(){
  let names:string[];try{names=readdirSync(this.recordDirectory);}catch(error:any){if(error.code==='ENOENT')return[];throw new AppFileOwnershipError('Android file ownership directory is unavailable');}
  if(names.length>200)throw new AppFileOwnershipError('Android file ownership inventory exceeds its bound');
  return names.filter(name=>name.endsWith('.json')).map(name=>{
   let record:OwnedFiles;try{const file=path.join(this.recordDirectory,name),info=lstatSync(file);if(!info.isFile()||info.isSymbolicLink()||info.size>4096)throw new Error('invalid record file');record=Ownership.parse(JSON.parse(readFileSync(file,'utf8')));}catch{throw new AppFileOwnershipError('Android file durable ownership is invalid; inspect '+this.recordDirectory);}
   if(record.serial!==this.device.id||name!==record.id+'.json')throw new AppFileOwnershipError('Android file durable ownership does not match its device');return record;
  });
 }
 private async save(record:OwnedFiles){
  await mkdir(this.recordDirectory,{recursive:true,mode:0o700});const file=path.join(this.recordDirectory,record.id+'.json'),temporary=file+'.'+randomUUID()+'.tmp';
  const handle=await open(temporary,'wx',0o600);try{await handle.writeFile(JSON.stringify(Ownership.parse(record)));await handle.sync();}finally{await handle.close();}
  await rename(temporary,file);const directory=await open(this.recordDirectory,'r');try{await directory.sync();}finally{await directory.close();}
 }
 private assertNoPull(){if(this.pulling)throw new AppFileOwnershipError('Full pull consumer is still pending; resource ownership must be retained');}
 assertQuiescent(){
  this.assertNoPull();  this.host.assertClosed();
  for(const record of this.records())if(!this.owned.has(record.id)||record.pid!==process.pid||record.state!=='ready')
   throw new AppFileOwnershipError('Android file tool ownership is unresolved; close/release must confirm remote cleanup before other device operations');
 }
 private validate(appId:string){
  app.parse(appId);if(this.device.platform!=='android'||this.device.kind!=='simulator'||!/^emulator-\d+$/.test(this.device.id))
   throw new ActionRejectedError('Android App 文件公共适配当前只支持明确模拟器');
 }
 private async capture(args:string[],timeout:number,maxBytes=16384,signal?:AbortSignal){return this.host.capture(await this.adb(),['-s',this.device.id,...args],timeout,maxBytes,signal);}
 private async shell(args:string[],timeout:number,signal?:AbortSignal){
  const output=await this.capture(['shell',args.map(quote).join(' ')],timeout,16384,signal);
  if(output.code!==0||output.signal)throw new ActionRejectedError('所选 Android App 文件工具命令被拒绝');
  try{return new TextDecoder('utf-8',{fatal:true}).decode(output.raw).trim();}catch{throw new ActionRejectedError('Android App 文件元数据不是 UTF-8');}
 }
 private app(record:Pick<OwnedFiles,'appId'|'user'>,args:string[]){return['run-as',record.appId,'--user',record.user,...args];}
 private tool(record:OwnedFiles,args:string[]){
  if(!record.toolDirectoryIdentity||!record.helperIdentity)throw new AppFileOwnershipError('Android tool directory/entry identity is unconfirmed');
  // cwd pins the admitted directory after each identity check. An App replacing
  // code_cache or moving its tool directory cannot redirect relative tool IO.
  const command='[ "$(stat -c %u:%d:%i .)" = '+quote(record.rootIdentity)+' ] && cd code_cache && [ "$(stat -c %u:%d:%i .)" = '+quote(record.cacheIdentity)+' ] && cd '+quote('vela-'+record.id)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.toolDirectoryIdentity)+' ] && [ "$(stat -c %u:%d:%i vela-app-files)" = '+quote(record.helperIdentity)+' ] && exec '+args.map(quote).join(' ');
  return this.app(record,['sh','-c',command]);
 }
 private async root(appId:string,budget:AppFileBudget){
  const user=await budget.read((timeout,signal)=>this.shell(['am','get-current-user'],timeout,signal));if(!/^\d+$/.test(user))throw new ActionRejectedError('Android 当前用户身份无效');
  const selected={appId,user},uid=Number(await budget.read((timeout,signal)=>this.shell(this.app(selected,['id','-u']),timeout,signal)));
  if(!Number.isSafeInteger(uid)||uid<=0)throw new ActionRejectedError('所选 App 不可 run-as 或 UID 无效');
  const container=await budget.read((timeout,signal)=>this.shell(this.app(selected,['pwd']),timeout,signal));
  if(container!=='/data/user/'+user+'/'+appId)throw new ActionRejectedError('run-as 未返回所选用户和 App 的明确数据容器');
  const rootIdentity=await budget.read((timeout,signal)=>this.shell(this.app(selected,['stat','-c','%u:%d:%i','.']),timeout,signal));
  if(!identity.safeParse(rootIdentity).success||Number(rootIdentity.split(':')[0])!==uid)throw new ActionRejectedError('Android App 数据容器归属不一致');
  return{user,uid,rootIdentity};
 }
 private sameRoot(record:OwnedFiles,current:Awaited<ReturnType<AndroidAppFiles['root']>>){
  if(record.user!==current.user||record.uid!==current.uid||record.rootIdentity!==current.rootIdentity)throw new AppFileOwnershipError('Android current user/App container changed; tool cleanup ownership retained');
 }
 private async asset(budget:AppFileBudget,mutation=false,transfer=false,push=false){
  const abi=await budget.read((timeout,signal)=>this.shell(['getprop','ro.product.cpu.abi'],timeout,signal)),key=({ 'arm64-v8a':'linux-arm64',x86_64:'linux-amd64'} as Record<string,string>)[abi];
  if(!key)throw new ActionRejectedError('当前 Android ABI 没有已验证的 App 文件工具');
  const asset=await verifiedAppFileAsset(key as 'linux-arm64'|'linux-amd64',budget,true,mutation?'protected-mutation':undefined,transfer,push,push);return{local:asset.file,sha256:asset.sha256};
 }
 private async confirmTool(record:OwnedFiles,budget:AppFileBudget){
  this.sameRoot(record,await this.root(record.appId,budget));
  const hash=await budget.read((timeout,signal)=>this.shell(this.tool(record,['sha256sum','vela-app-files']),timeout,signal));
  if(hash.split(/\s+/)[0]!==record.sha256)throw new AppFileOwnershipError('Android prepared file helper changed; ownership retained');
  const found=await budget.read((timeout,signal)=>this.shell(this.tool(record,['stat','-c','%u:%d:%i','gate']),timeout,signal));
  if(found!==record.gateIdentity)throw new AppFileOwnershipError('Android prepared file gate changed; ownership retained');
 }
 async prepare(appId:string,input:{timeoutMs?:number}={},signal?:AbortSignal){
  this.validate(appId);this.assertQuiescent();if(this.records().length)throw new ActionRejectedError('文件工具已准备；请先显式释放，读取不会重复安装');
  const options=AppFilePreparationOptions.parse(input),budget=new AppFileBudget(options.timeoutMs,signal);let record:OwnedFiles|undefined;
  try{
   const current=await this.root(appId,budget),asset=await this.asset(budget);
   const cacheStat=await budget.read((timeout,signal)=>this.shell(this.app({appId,user:current.user},['stat','-c','%F:%u:%d:%i','code_cache']),timeout,signal));
   if(!cacheStat.startsWith('directory:'+current.uid+':')||!identity.safeParse(cacheStat.slice('directory:'.length)).success)throw new ActionRejectedError('App code_cache 不是明确的自有普通目录');
   const cacheIdentity=cacheStat.slice('directory:'.length);
   record={version:1,id:'files_'+randomUUID().replaceAll('-',''),serial:this.device.id,pid:process.pid,appId,...current,cacheIdentity,sha256:asset.sha256,gateToken:randomUUID().replaceAll('-',''),state:'preparing'};
   // Durable intent precedes every remote preparation. No absence-based recovery.
   await this.save(record);this.owned.add(record.id);
   const pushed=await budget.read((timeout,signal)=>this.capture(['push',asset.local,staging(record!)],timeout,4096,signal));if(pushed.code!==0||pushed.signal)throw new Error('tool push failed');
   const run=(args:string[])=>budget.read((timeout,signal)=>this.shell(args,timeout,signal));
   await run(['chmod','0755',staging(record)]);if((await run(['sha256sum',staging(record)])).split(/\s+/)[0]!==record.sha256)throw new Error('staged tool hash mismatch');
   const command='[ "$(stat -c %u:%d:%i .)" = '+quote(record.rootIdentity)+' ] && cd code_cache && [ "$(stat -c %u:%d:%i .)" = '+quote(record.cacheIdentity)+' ] && mkdir '+quote('vela-'+record.id)+' && cd '+quote('vela-'+record.id)+' && cp '+quote(staging(record))+' vela-app-files && chmod 0755 vela-app-files && umask 077 && printf %s '+quote('vela-files-gate-v1 '+record.gateToken+' active\n')+' > gate && stat -c %u:%d:%i . vela-app-files gate';
   const admitted=(await run(this.app(record,['sh','-c',command]))).split('\n');
   if(admitted.length!==3||admitted.some(value=>!identity.safeParse(value).success||Number(value.split(':')[0])!==record!.uid))throw new Error('prepared tool inode admission failed');
   [record.toolDirectoryIdentity,record.helperIdentity,record.gateIdentity]=admitted;
   await this.confirmTool(record,budget);budget.check();record.state='ready';await this.save(record);budget.check();
   return AppFilePreparation.parse({protocol:1,appId,deviceId:this.device.id,source:'android-run-as',preparationId:record.id,containerIdentity:record.rootIdentity,helperSha256:record.sha256,
    temporaryDirectory:directory(record),prepared:true,warnings:['显式暂存原生工具到 App code_cache，并保留唯一 adb 临时文件；释放或会话关闭负责清理。','准备结果不证明业务广告或文件并发快照完整。']});
  }catch(error){if(record)throw new AppFileOwnershipError('Android file preparation was dispatched but is not confirmed; durable intent retained: '+String(error));throw error;}
  finally{budget.close();}
 }
 private async control(record:OwnedFiles,mode:'drain'|'revoke'){
  if(!record.gateIdentity)throw new AppFileOwnershipError('Android file preparation lacks a confirmed gate; inspect durable intent before cleanup');
  const token='files_'+randomUUID().replaceAll('-','');
  const output=await this.capture(['exec-out',this.tool(record,['./vela-app-files','--'+mode+'-gate','gate','--gate-id',record.gateIdentity,'--gate-token',record.gateToken,'--owner',token]).map(quote).join(' ')],12000,4096);
  if(output.code!==0||output.signal)throw new AppFileOwnershipError('Android remote gate '+mode+' is unconfirmed; ownership retained');
  parseAppFileGateFrames(output.raw,token,record.uid,record.gateIdentity,record.gateToken,mode==='revoke'?'revoked':'drained');
  if(mode==='revoke')await this.revocations.record(this.resource(record),record.gateIdentity,record.gateToken,token,output.raw);
 }
 async files(appId:string,input:AppFileOptions,signal?:AbortSignal){
  this.validate(appId);this.assertQuiescent();const options=AppFileRequest.parse(input),matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));
  if(matches.length!==1)throw new ActionRejectedError('Android 文件读取需要先显式 prepareFiles；不会往 App 容器安装工具');
  const record=matches[0]!,budget=new AppFileBudget(options.timeoutMs,signal),startedAt=new Date().toISOString();let launched=false;
  try{
   await this.confirmTool(record,budget);budget.check();record.state='reading';await this.save(record);launched=true;
   const token='files_'+randomUUID().replaceAll('-',''),output=await budget.read((timeout,signal)=>this.capture(['exec-out',this.tool(record,['./vela-app-files','--root','/data/user/'+record.user+'/'+record.appId,'--owner',token,
    '--request-b64',Buffer.from(JSON.stringify({...options,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,
    '--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken]).map(quote).join(' ')],timeout,Math.max(4096,Math.ceil(options.maxBytes*4/3)+16384),signal));
   const frames=parseAppFileFrames(output.raw,token,record.uid,options);if(output.code!==0||output.signal)throw new ActionRejectedError('Android App 文件读取未正常结束');
   await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return validateAppFileCapture({...frames.result,appId,deviceId:this.device.id,source:'android-run-as',scope:'app-data',containerIdentity:record.rootIdentity,helperSha256:record.sha256,
    startedAt,endedAt:new Date().toISOString(),warnings:['只覆盖所选当前用户的 App 数据容器；观察不是原子快照。','目录枚举完成不能证明并发场景下文件不存在；changedDuringRead:false 不证明没有并发修改。']},appId,this.device.id,this.device.platform,options);
  }catch(error){
   if(launched){
    try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}
    catch(cleanup){throw new AppFileOwnershipError('Android file read failed and remote revocation is unconfirmed: '+String(cleanup));}
   }
   throw error;
  }finally{budget.close();}
 }
 private resource(record:OwnedFiles){return{deviceId:this.device.id,appId:record.appId,platform:'android' as const,containerIdentity:record.rootIdentity,helperSha256:record.sha256,resourceId:record.id,uid:record.uid};}
 private pullStore(appId:string){return new AppFilePullStore({deviceId:this.device.id,appId,platform:'android'});}
 async pullOutcome(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).outcome(transferId);}
 async pendingPulls(appId:string){this.validate(appId);return this.pullStore(appId).pending();}
 async acknowledgePull(appId:string,transferId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.pullStore(appId).acknowledge(transferId,acceptUnknown,owner=>this.confirmMutationQuiescence(owner));}
 async readPullChunk(appId:string,transferId:string,offset:string,maxBytes:number){this.validate(appId);return this.pullStore(appId).readChunk(transferId,offset,maxBytes);}
 async removePullArtifact(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).removeArtifact(transferId);}
 private ledger(appId:string){return new AppFileMutationLedger({deviceId:this.device.id,appId,platform:'android'});}
 async mutationOutcome(appId:string,mutationId:string){this.validate(appId);return this.ledger(appId).outcome(mutationId);}
 async pendingMutations(appId:string){this.validate(appId);return this.ledger(appId).pending();}
 async acknowledgeMutation(appId:string,mutationId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.ledger(appId).acknowledge(mutationId,acceptUnknown,owner=>this.confirmMutationQuiescence(owner));}
 async confirmMutationQuiescence(owner:AppFileMutationOwner){
  this.validate(owner.appId);if(owner.deviceId!==this.device.id||owner.platform!=='android')throw new AppFileOwnershipError('Mutation resource belongs to another device/platform');this.host.assertClosed();
  const record=this.records().find(value=>value.id===owner.resourceId);
  if(record){
   const {nativeOwner,...expected}=owner;if(Object.entries(this.resource(record)).some(([key,value])=>(expected as any)[key]!==value))throw new AppFileOwnershipError('Mutation resource binding changed');
   if(!this.owned.has(record.id)){let dead=false;try{process.kill(record.pid,0);}catch(error:any){dead=error.code==='ESRCH';}if(!dead)throw new AppFileOwnershipError('Another file resource owner is live');this.owned.add(record.id);}
   await this.remove(record);
  }
  await this.revocations.confirm(owner);
 }
 async mutate(appId:string,input:AppFileMutationOptions,signal?:AbortSignal):Promise<AppFileMutationOutcome>{
  this.validate(appId);const request=AppFileMutationRequest.parse(input),ledger=this.ledger(appId),existing=await ledger.existing(request);if(existing)return existing;
  if((await this.pushLedger(appId).pending()).length||(await this.pullStore(appId).pending()).length)throw new ActionRejectedError('Unresolved pull must be acknowledged before a new file mutation');
  this.assertQuiescent();const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1)throw new ActionRejectedError('Android mutation requires explicit file tool preparation');
  const record=matches[0]!,budget=new AppFileBudget(request.timeoutMs,signal),nativeOwner='files_'+randomUUID().replaceAll('-','');let started:Awaited<ReturnType<AppFileMutationLedger['begin']>>|undefined;
  try{
   const asset=await this.asset(budget,true);
   if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared mutation helper does not match the admitted manifest');
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);budget.check();
   started=await ledger.begin(request,{...this.resource(record),nativeOwner});if(!started.created)return started.outcome;
   record.state='reading';await this.save(record);budget.check();
   const {mutationId,...nativeRequest}=request;
   const output=await budget.read((timeout,signal)=>this.capture(['exec-out',this.tool(record,['./vela-app-files','--root','/data/user/'+record.user+'/'+record.appId,'--owner',nativeOwner,
    '--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,
    '--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken,'--protected-path',directory(record),'--protected-id',record.toolDirectoryIdentity!]).map(quote).join(' ')],timeout,16384,signal));
   if(output.signal)throw new AppFileOwnershipError('Mutation host transport was interrupted');
   let parsed:ReturnType<typeof parseAppFileMutationFrames>|undefined,refused:NativeAppFileMutationRejected|undefined;
   try{parsed=parseAppFileMutationFrames(output.raw,nativeOwner,record.uid,request);}catch(error){if(error instanceof NativeAppFileMutationRejected)refused=error;else throw error;}
   if(!refused&&output.code!==0)throw new AppFileOwnershipError('Mutation host transport did not exit normally');
   await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return refused?await ledger.reject(request.mutationId,started.ownerToken,refused.nativeCode):await ledger.complete(request.mutationId,started.ownerToken,parsed!.result);
  }catch(error){
   if(started?.created){
    let reason=String(error);try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}catch(cleanup){reason+='; native revocation unconfirmed: '+String(cleanup);}
    return await ledger.unknown(request.mutationId,started.ownerToken,reason);
   }throw error;
  }finally{budget.close();}
 }
 async pull(appId:string,input:AppFilePullOptions,signal?:AbortSignal){
  this.validate(appId);const request=AppFilePullRequest.parse(input),budget=new AppFileBudget(request.timeoutMs,signal);
  try{return await this.receivePull(appId,request,budget);}finally{budget.close();}
 }
 private async receivePull(appId:string,request:AppFilePullOptions,budget:AppFileBudget){
  const store=this.pullStore(appId),existing=await budget.read(()=>store.existing(request));if(existing)return existing;
  if((await budget.read(()=>this.pushLedger(appId).pending())).length||(await budget.read(()=>this.ledger(appId).pending())).length||(await budget.read(()=>store.pending())).length)throw new ActionRejectedError('Unresolved file outcome must be acknowledged before a new pull');
  this.assertQuiescent();const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1)throw new ActionRejectedError('android pull requires explicit file tool preparation');
  const record=matches[0]!,nativeOwner='files_'+randomUUID().replaceAll('-','');let started:Awaited<ReturnType<AppFilePullStore['begin']>>|undefined;
  this.pulling=true;try{
   const asset=await this.asset(budget,false,true);if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared pull helper does not match the transfer manifest');
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);budget.check();started=await store.begin(request,{...this.resource(record),nativeOwner});if(!started.created)return started.outcome;
   record.state='reading';await this.save(record);budget.check();const {transferId,...nativeRequest}=request;
   const outcome=await store.receive(transferId,started.ownerToken,async sink=>{
    const file=await this.adb();budget.check();const captured=await budget.read((timeout,signal)=>this.host.stream(file,['-s',this.device.id,'exec-out',this.tool(record,['./vela-app-files','--root','/data/user/'+record.user+'/'+record.appId,'--owner',nativeOwner,
     '--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(600000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,'--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken]).map(quote).join(' ')],timeout,
     stdout=>receiveAppFilePull(stdout,request,{owner:nativeOwner,uid:record.uid},sink,signal),signal));return{completion:captured.value,exitCode:captured.code,exitSignal:captured.signal};
   },async binding=>{if(binding.resourceId!==record.id||binding.nativeOwner!==nativeOwner)throw new AppFileOwnershipError('Pull resource binding changed');await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);},()=>budget.check());
   if(outcome.state!=='completed'){record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}return outcome;
  }catch(error){
   if(started?.created){
    let reason=String(error);try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}catch(cleanup){reason+='; original pull revocation unconfirmed: '+String(cleanup);}
    const retained=await store.outcome(request.transferId);if(retained?.state==='intent')return store.unknown(request.transferId,started.ownerToken,reason);if(retained)return retained;
   }throw error;
  }finally{this.pulling=false;}
 }

 private pushLedger(appId:string){return new AppFilePushLedger({deviceId:this.device.id,appId,platform:'android'});}
 async pushOutcome(appId:string,transferId:string){this.validate(appId);return this.pushLedger(appId).outcome(transferId);}
 async pendingPushes(appId:string){this.validate(appId);return this.pushLedger(appId).pending();}
 async acknowledgePush(appId:string,transferId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.pushLedger(appId).acknowledge(transferId,acceptUnknown,owner=>this.confirmMutationQuiescence(owner));}
 async push(appId:string,input:AppFilePushOptions,signal?:AbortSignal){
  this.validate(appId);const request=AppFilePushRequest.parse(input),ledger=this.pushLedger(appId),budget=new AppFileBudget(request.timeoutMs,signal);
  try{const existing=await budget.read(()=>ledger.existing(request));if(existing){budget.close();return existing;}
   if((await budget.read(()=>this.ledger(appId).pending())).length||(await budget.read(()=>this.pullStore(appId).pending())).length)throw new ActionRejectedError('Unresolved file outcome must be acknowledged before upload');this.assertQuiescent();
  }catch(error){budget.close();throw error;}
  const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1){budget.close();throw new ActionRejectedError('android upload requires explicit file preparation');}
  const record=matches[0]!,nativeOwner='files_'+randomUUID().replaceAll('-','');let started:Awaited<ReturnType<AppFilePushLedger['begin']>>|undefined;
  this.pulling=true;try{
   const asset=await this.asset(budget,false,false,true);if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared helper does not support the admitted streamed upload');
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);const parentIdentity=await budget.read((timeout,signal)=>this.shell(this.app(record,['stat','-c','%u:%d:%i',path.posix.dirname(request.path)]),timeout,signal));identity.parse(parentIdentity);
   const source=await new AppFileSourceStore({deviceId:this.device.id,appId,platform:'android'}).producer(request.sourceId,request.bytes,request.sha256);budget.check();
   started=await ledger.begin(request,{...this.resource(record),nativeOwner},parentIdentity);if(!started.created)return started.outcome;record.state='reading';await this.save(record);budget.check();
   const nativeRequest=NativeAppFileStreamPushRequest.parse({...request,operation:'push-stream',transferId:request.transferId.slice(9),parentIdentity,timeoutMs:await budget.read(async timeout=>Math.max(100,Math.min(600000,timeout)))}),file=await this.adb();budget.check();
   let parsed:Awaited<ReturnType<typeof sendAppFilePush>>|undefined,refused:NativeAppFilePushRejected|undefined;
   try{parsed=await sendAppFilePush(this.host,budget,file,['-s',this.device.id,'shell','-T',this.tool(record,['./vela-app-files','--root','/data/user/'+record.user+'/'+record.appId,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify(nativeRequest)).toString('base64'),'--root-id',record.rootIdentity,'--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken,'--protected-path',directory(record),'--protected-id',record.toolDirectoryIdentity!]).map(quote).join(' ')],nativeRequest,{owner:nativeOwner,uid:record.uid},source);}catch(error){if(error instanceof NativeAppFilePushRejected)refused=error;else throw error;}
   await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return refused?await ledger.reject(request.transferId,started.ownerToken,refused.nativeCode):await ledger.complete(request.transferId,started.ownerToken,AppFilePushResult.parse(parsed!.result));
  }catch(error){
   if(started?.created){let reason=String(error);try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}catch(cleanup){reason+='; upload resource revocation unconfirmed: '+String(cleanup);}return ledger.unknown(request.transferId,started.ownerToken,reason);}throw error;
  }finally{budget.close();this.pulling=false;}
 }

 async cleanupPush(appId:string,transferId:string){
  this.validate(appId);const ledger=this.pushLedger(appId),outcome=await ledger.outcome(transferId);if(!outcome)throw new ActionRejectedError('No retained upload exists');if(outcome.artifactsRemovedAt)return outcome;if(['intent','unknown'].includes(outcome.state)&&!outcome.acknowledgedAt)throw new ActionRejectedError('Explicit unknown acknowledgment must precede cleanup');this.assertQuiescent();
  const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1)throw new ActionRejectedError('android upload artifact cleanup requires explicit file preparation');const record=matches[0]!,budget=new AppFileBudget(15000),nativeOwner='files_'+randomUUID().replaceAll('-','');
  this.pulling=true;try{
   const asset=await this.asset(budget,false,false,true);if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared cleanup helper does not match manifest');this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);if(record.rootIdentity!==outcome.binding.containerIdentity)throw new AppFileOwnershipError('Original upload container changed');
   if(record.id===outcome.binding.resourceId){if(Object.entries(this.resource(record)).some(([key,value])=>(outcome.binding as any)[key]!==value))throw new AppFileOwnershipError('Original upload resource binding changed');await this.control(record,'drain');}else await this.revocations.confirm(outcome.binding);
   record.state='reading';await this.save(record);const nativeRequest=NativeAppFileStreamPushRequest.parse({...outcome.request,operation:'push-stream',transferId:transferId.slice(9),parentIdentity:outcome.parentIdentity,timeoutMs:10000}),output=await budget.read((timeout,signal)=>this.capture(['exec-out',this.tool(record,['./vela-app-files','--root','/data/user/'+record.user+'/'+record.appId,'--owner',nativeOwner,'--request-b64',Buffer.from(JSON.stringify({...nativeRequest,operation:'push-cleanup'})).toString('base64'),'--root-id',record.rootIdentity,'--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken,'--protected-path',directory(record),'--protected-id',record.toolDirectoryIdentity!]).map(quote).join(' ')],timeout,16384,signal));
   parseAppFilePushCleanup(output.raw,nativeRequest,{owner:nativeOwner,uid:record.uid},{code:output.code,signal:output.signal});await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();return ledger.artifactsRemoved(transferId,outcome);
  }catch(error){if(record.state==='reading')try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='revoked';await this.save(record);}catch(cleanup){throw new AppFileOwnershipError('Upload cleanup resource revocation unconfirmed: '+String(cleanup));}throw error;}finally{budget.close();this.pulling=false;}
 }
 private async remove(record:OwnedFiles){
  if(record.state==='preparing'||!record.gateIdentity)throw new AppFileOwnershipError('Android tool preparation is uncertain; delayed writes cannot be excluded, so cleanup/lease release is blocked');
  const budget=new AppFileBudget(15000);
  try{
   this.sameRoot(record,await this.root(record.appId,budget));
   if(record.state!=='cleanup'){
    await this.confirmTool(record,budget);record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);
   }
   // cwd pins cleanup to the admitted cache/tool directory. A confirmed revoke
   // makes retries safe after an interrupted removal; they never create files.
   const name='vela-'+record.id,checks=[['vela-app-files',record.helperIdentity],['gate',record.gateIdentity]].map(([name,id])=>
    'if [ -e '+quote(name!)+' ] || [ -L '+quote(name!)+' ]; then [ "$(stat -c %u:%d:%i '+quote(name!)+')" = '+quote(id!)+' ] && rm '+quote(name!)+' || exit 1; fi').join('; ');
   const remove='[ "$(stat -c %u:%d:%i .)" = '+quote(record.rootIdentity)+' ] && cd code_cache && [ "$(stat -c %u:%d:%i .)" = '+quote(record.cacheIdentity)+' ] || exit 1; '+
    'if [ -e '+quote(name)+' ] || [ -L '+quote(name)+' ]; then cd '+quote(name)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.toolDirectoryIdentity!)+' ] || exit 1; '+checks+
    '; cd .. && [ "$(stat -c %u:%d:%i .)" = '+quote(record.cacheIdentity)+' ] && rmdir '+quote(name)+' || exit 1; fi; printf removed';
   const removed=await budget.read((timeout,signal)=>this.shell(this.app(record,['sh','-c',remove]),timeout,signal));if(removed!=='removed')throw new AppFileOwnershipError('Android tool directory removal is unconfirmed');
   const present=await budget.read((timeout,signal)=>this.shell(['sh','-c','if [ -e '+quote(staging(record))+' ] || [ -L '+quote(staging(record))+' ]; then printf present; else printf absent; fi'],timeout,signal));
   if(present==='present'){
    const found=await budget.read((timeout,signal)=>this.shell(['sha256sum',staging(record)],timeout,signal));if(found.split(/\s+/)[0]!==record.sha256)throw new AppFileOwnershipError('Android adb staging file changed; refusal to remove');
    await budget.read((timeout,signal)=>this.shell(['rm',staging(record)],timeout,signal));
   }else if(present!=='absent')throw new AppFileOwnershipError('Android adb staging file presence is uncertain');
   await unlink(path.join(this.recordDirectory,record.id+'.json'));this.owned.delete(record.id);
  }catch(error){throw new AppFileOwnershipError('Android file tool cleanup is unconfirmed; ownership retained: '+String(error));}
  finally{budget.close();}
 }
 async release(appId:string){
  this.validate(appId);this.assertNoPull();this.host.assertClosed();const records=this.records().filter(record=>record.appId===appId),ids:string[]=[];
  for(const record of records){if(!this.owned.has(record.id))throw new AppFileOwnershipError('Android file tool belongs to another owner');await this.remove(record);ids.push(record.id);}
  return AppFileRelease.parse({protocol:1,appId,deviceId:this.device.id,source:'android-run-as',preparationIds:ids,released:true});
 }
 async close(){
  this.assertNoPull();this.host.assertClosed();
  for(const record of this.records()){
   if(!this.owned.has(record.id)){
    let dead=false;try{process.kill(record.pid,0);}catch(error:any){dead=error.code==='ESRCH';}
    if(!dead)throw new AppFileOwnershipError('Another Android file tool owner is still live; cleanup blocked');this.owned.add(record.id);
   }
   await this.remove(record);
  }
 }
}
