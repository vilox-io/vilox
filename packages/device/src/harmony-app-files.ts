import {AppFilePullStore} from './app-file-pull-store.js';
import {AppFilePullRequest,type AppFilePullOptions} from './app-file-pull-contract.js';
import {receiveAppFilePull} from './app-file-pull-stream.js';
import {AppFileRevocations} from './app-file-revocations.js';
import {AppFileMutationLedger,type AppFileMutationOutcome} from './app-file-mutation-ledger.js';
import {AppFileMutationRequest,parseAppFileMutationFrames,NativeAppFileMutationRejected,type AppFileMutationOptions,type AppFileMutationOwner} from './app-file-mutations.js';
import {mkdir,open,rename,unlink} from 'node:fs/promises';
import {readdirSync,readFileSync,lstatSync} from 'node:fs';
import {randomUUID,createHash} from 'node:crypto';import os from 'node:os';import path from 'node:path';import {z} from 'zod';
import type {Device} from './contracts.js';import {hdcPath} from './harmony-transport.js';import {bytesHash} from './identity.js';
import {ActionRejectedError} from './errors.js';
import {AppFileRequest,AppFilePreparationOptions,AppFilePreparation,AppFileRelease,type AppFileOptions} from './app-files-contract.js';
import {AppFileBudget,AppFileProcessOwner,AppFileOwnershipError,parseAppFileFrames,parseAppFileGateFrames,validateAppFileCapture,verifiedAppFileAsset} from './app-files.js';

const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'",identity=z.string().regex(/^\d+:\d+:\d+$/),bundleId=z.string().regex(/^[A-Za-z0-9_.-]+$/);
const dataRegion='data/storage/el2/base',toolBase='/data/local/tmp';
/** Official debug view, not a guessed dataDir or a /proc/AppPID/root fallback. */
export function harmonyFileRootProof(bundle:any,appId:string,cwd:string,stat:string,mounts:string){
 const info=bundle?.applicationInfo,match=/^\/mnt\/debug\/(\d+)\/debug_hap\/([A-Za-z0-9_.-]+)$/.exec(cwd);
 if(bundle?.name!==appId||info?.bundleName!==appId||info.debug!==true||!Number.isSafeInteger(info.uid)||info.uid<=0||!match||match[2]!==appId)
  throw new ActionRejectedError('Harmony 所选 App debug 身份或官方目录无法确认');
 if(!stat.startsWith('directory:'+info.uid+':')||!identity.safeParse(stat.slice('directory:'.length)).success)throw new ActionRejectedError('Harmony EL2 根不是所选 App 的明确普通目录');
 const rows=mounts.split('\n').flatMap(line=>{const parts=line.split(' - ');if(parts.length!==2)return[];const before=parts[0]!.split(' '),after=parts[1]!.split(' ');return[{line,root:before[3],target:before[4],type:after[0],source:after[1]}];});
 const view=rows.filter(row=>row.target===cwd),lower='/mnt/debugtmp/'+match[1]+'/debug_hap/'+appId;
 if(view.length!==1||view[0]!.type!=='sharefs'||view[0]!.source!==lower)throw new ActionRejectedError('Harmony 官方 sharefs 视图绑定无法确认');
 const base=rows.filter(row=>row.target===lower+'/'+dataRegion);
 if(base.length!==1||base[0]!.type!=='ext4'||base[0]!.root!=='/app/el2/'+match[1]+'/base/'+appId)throw new ActionRejectedError('Harmony 所选 App EL2 下层绑定无法确认');
 // sharefs masks st_dev as 0. Its stat identity is admitted independently;
 // do not compare it as if it were the lower bind's ext4 device number.
 return{appUid:info.uid as number,debugCwd:cwd,rootIdentity:stat.slice('directory:'.length),
  mountProof:createHash('sha256').update(view[0]!.line+'\n'+base[0]!.line).digest('hex')};
}
const Ownership=z.object({version:z.literal(1),id:z.string().regex(/^files_[a-f0-9]{32}$/),serial:z.string().min(1),pid:z.number().int().positive(),appId:bundleId,
 appUid:z.number().int().positive(),debugCwd:z.string().regex(/^\/mnt\/debug\/\d+\/debug_hap\/[A-Za-z0-9_.-]+$/),rootIdentity:identity,mountProof:z.string().regex(/^[a-f0-9]{64}$/),
 toolUid:z.number().int().positive(),baseIdentity:identity,sha256:z.string().regex(/^[a-f0-9]{64}$/),gateToken:z.string().regex(/^[a-f0-9]{32}$/),
 directoryIdentity:identity.optional(),helperIdentity:identity.optional(),gateIdentity:identity.optional(),state:z.enum(['preparing','ready','reading','revoking','cleanup'])}).strict()
 .refine(value=>value.state==='preparing'||!!(value.directoryIdentity&&value.helperIdentity&&value.gateIdentity));
type OwnedFiles=z.infer<typeof Ownership>;
const directory=(record:OwnedFiles)=>'vela-'+record.id;
const remoteDirectory=(record:OwnedFiles)=>toolBase+'/'+directory(record);

/** Shell-owned device staging is explicit and separate from App user data. */
export class HarmonyAppFiles {
 private pulling=false;private host=new AppFileProcessOwner();private owned=new Set<string>();private recordDirectory:string;private revocations:AppFileRevocations;
 constructor(private device:Device,private transport:()=>Promise<string>=hdcPath,root=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'harmony-files')){
  this.recordDirectory=path.join(root,bytesHash(Buffer.from(device.id)));this.revocations=new AppFileRevocations(path.join(root,'revocations'));
 }
 private records(){
  let names:string[];try{names=readdirSync(this.recordDirectory);}catch(error:any){if(error.code==='ENOENT')return[];throw new AppFileOwnershipError('Harmony file ownership directory is unavailable');}
  if(names.length>200)throw new AppFileOwnershipError('Harmony file ownership inventory exceeds its bound');
  return names.filter(name=>name.endsWith('.json')).map(name=>{
   let record:OwnedFiles;try{const file=path.join(this.recordDirectory,name),info=lstatSync(file);if(!info.isFile()||info.isSymbolicLink()||info.size>4096)throw new Error('invalid record');record=Ownership.parse(JSON.parse(readFileSync(file,'utf8')));}catch{throw new AppFileOwnershipError('Harmony file durable ownership is invalid; inspect '+this.recordDirectory);}
   if(record.serial!==this.device.id||name!==record.id+'.json')throw new AppFileOwnershipError('Harmony file ownership does not match its device');return record;
  });
 }
 private async save(record:OwnedFiles){
  await mkdir(this.recordDirectory,{recursive:true,mode:0o700});const file=path.join(this.recordDirectory,record.id+'.json'),temporary=file+'.'+randomUUID()+'.tmp';
  const handle=await open(temporary,'wx',0o600);try{await handle.writeFile(JSON.stringify(Ownership.parse(record)));await handle.sync();}finally{await handle.close();}
  await rename(temporary,file);const directory=await open(this.recordDirectory,'r');try{await directory.sync();}finally{await directory.close();}
 }
 private assertNoPull(){if(this.pulling)throw new AppFileOwnershipError('Full pull consumer is still pending; resource ownership must be retained');}
 assertQuiescent(){
  this.assertNoPull();  this.host.assertClosed();for(const record of this.records())if(!this.owned.has(record.id)||record.pid!==process.pid||record.state!=='ready')
   throw new AppFileOwnershipError('Harmony file tool ownership is unresolved; cleanup must precede other device operations');
 }
 private validate(appId:string){
  bundleId.parse(appId);const match=/^(127\.0\.0\.1|localhost):(\d+)$/.exec(this.device.id);
  if(this.device.platform!=='harmony'||this.device.kind!=='simulator'||!match||Number(match[2])<1||Number(match[2])>65535)throw new ActionRejectedError('Harmony App 文件公共通道当前只支持明确的本机模拟器');
 }
 private async capture(args:string[],timeout:number,maxBytes=131072,signal?:AbortSignal){return this.host.capture(await this.transport(),['-t',this.device.id,...args],timeout,maxBytes,signal);}
 private async shell(args:string[],timeout:number,signal?:AbortSignal,appId?:string){
  const output=await this.capture(['shell',...(appId?['-b',appId]:[]),args.map(quote).join(' ')],timeout,131072,signal);
  if(output.code!==0||output.signal)throw new ActionRejectedError('Harmony 文件元数据命令未正常结束');
  let text:string;try{text=new TextDecoder('utf-8',{fatal:true}).decode(output.raw).trim();}catch{throw new ActionRejectedError('Harmony 文件元数据不是 UTF-8');}
  if(text.startsWith('[Fail]'))throw new ActionRejectedError('Harmony 官方 debug/文件命令被拒绝');return text;
 }
 private async root(appId:string,budget:AppFileBudget){
  const run=(args:string[],context=false)=>budget.read((timeout,signal)=>this.shell(args,timeout,signal,context?appId:undefined));
  const raw=await run(['bm','dump','-n',appId]);let bundle:any;try{const start=raw.indexOf('{');if(start<0)throw new Error('missing bundle');bundle=JSON.parse(raw.slice(start));}catch{throw new ActionRejectedError('Harmony 无法读取所选 App 的明确 bundle 身份');}
  const cwd=await run(['pwd'],true),stat=await run(['stat','-c','%F:%u:%d:%i',dataRegion],true),mounts=await run(['cat','/proc/self/mountinfo'],true);
  return harmonyFileRootProof(bundle,appId,cwd,stat,mounts);
 }
 private sameRoot(record:OwnedFiles,current:ReturnType<typeof harmonyFileRootProof>){
  if(record.appUid!==current.appUid||record.debugCwd!==current.debugCwd||record.rootIdentity!==current.rootIdentity||record.mountProof!==current.mountProof)
   throw new AppFileOwnershipError('Harmony selected App root/debug binding changed; ownership retained');
 }
 private tool(record:OwnedFiles,args:string[]){
  if(!record.directoryIdentity||!record.helperIdentity)throw new AppFileOwnershipError('Harmony tool directory/helper admission is incomplete');
  const command='cd '+quote(toolBase)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.baseIdentity)+' ] && cd '+quote(directory(record))+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.directoryIdentity)+' ] && [ "$(stat -c %u:%d:%i vela-app-files)" = '+quote(record.helperIdentity)+' ] && exec '+args.map(quote).join(' ');
  return['sh','-c',command];
 }
 private async confirmTool(record:OwnedFiles,budget:AppFileBudget){
  const hash=await budget.read((timeout,signal)=>this.shell(this.tool(record,['sha256sum','vela-app-files']),timeout,signal));if(hash.split(/\s+/)[0]!==record.sha256)throw new AppFileOwnershipError('Harmony prepared helper bytes changed; ownership retained');
  const found=await budget.read((timeout,signal)=>this.shell(this.tool(record,['stat','-c','%u:%d:%i','gate']),timeout,signal));if(found!==record.gateIdentity)throw new AppFileOwnershipError('Harmony prepared gate identity changed; ownership retained');
 }
 async prepare(appId:string,input:{timeoutMs?:number}={},signal?:AbortSignal){
  this.validate(appId);this.assertQuiescent();if(this.records().length)throw new ActionRejectedError('Harmony 文件工具已准备，请先显式释放');
  const options=AppFilePreparationOptions.parse(input),budget=new AppFileBudget(options.timeoutMs,signal);let record:OwnedFiles|undefined;
  try{
   const run=(args:string[])=>budget.read((timeout,signal)=>this.shell(args,timeout,signal)),current=await this.root(appId,budget),uid=Number(await run(['id','-u']));
   if(!Number.isSafeInteger(uid)||uid<=0)throw new ActionRejectedError('Harmony 设备工具 UID 无法确认');
   const base=await run(['stat','-c','%F:%u:%d:%i',toolBase]);if(!base.startsWith('directory:'+uid+':')||!identity.safeParse(base.slice('directory:'.length)).success)throw new ActionRejectedError('Harmony 工具暂存根不是明确的自有普通目录');
   if(await run(['uname','-m'])!=='aarch64')throw new ActionRejectedError('当前 Harmony 模拟器 ABI 没有已实现的文件适配');
   const asset=await verifiedAppFileAsset('linux-arm64',budget,true);
   record={version:1,id:'files_'+randomUUID().replaceAll('-',''),serial:this.device.id,pid:process.pid,appId,...current,toolUid:uid,baseIdentity:base.slice('directory:'.length),sha256:asset.sha256,gateToken:randomUUID().replaceAll('-',''),state:'preparing'};
   await this.save(record);this.owned.add(record.id);
   const created=await run(['sh','-c','cd '+quote(toolBase)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.baseIdentity)+' ] && umask 077 && mkdir '+quote(directory(record))+' && stat -c %u:%d:%i '+quote(directory(record))]);
   if(!identity.safeParse(created).success||Number(created.split(':')[0])!==uid)throw new Error('staging directory admission failed');record.directoryIdentity=created;
   const sent=await budget.read((timeout,signal)=>this.capture(['file','send',asset.file,remoteDirectory(record!)+'/vela-app-files'],timeout,16384,signal));if(sent.code!==0||sent.signal)throw new Error('helper send failed');
   const setup='cd '+quote(remoteDirectory(record))+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.directoryIdentity)+' ] && chmod 0755 vela-app-files && umask 077 && printf %s '+quote('vela-files-gate-v1 '+record.gateToken+' active\n')+' > gate && stat -c %u:%d:%i vela-app-files gate';
   const admitted=(await run(['sh','-c',setup])).split('\n');if(admitted.length!==2||admitted.some(value=>!identity.safeParse(value).success||Number(value.split(':')[0])!==uid))throw new Error('helper/gate admission failed');[record.helperIdentity,record.gateIdentity]=admitted;
   await this.confirmTool(record,budget);this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return AppFilePreparation.parse({protocol:1,appId,deviceId:this.device.id,source:'harmony-debug-bundle',preparationId:record.id,containerIdentity:record.rootIdentity,helperSha256:record.sha256,
    temporaryDirectory:directory(record),temporaryScope:'device-staging',prepared:true,warnings:['显式暂存原生工具到设备临时目录；读取只覆盖官方 debug 视图的所选 App EL2 base。','未确认准备保留所有权并阻断交接；不修改 App 数据权限。']});
  }catch(error){if(record)throw new AppFileOwnershipError('Harmony file preparation is not confirmed; durable intent retained: '+String(error));throw error;}
  finally{budget.close();}
 }
 private async control(record:OwnedFiles,mode:'drain'|'revoke'){
  if(!record.gateIdentity)throw new AppFileOwnershipError('Harmony preparation lacks an admitted gate');const token='files_'+randomUUID().replaceAll('-','');
  const output=await this.capture(['shell',this.tool(record,['./vela-app-files','--'+mode+'-gate','gate','--gate-id',record.gateIdentity,'--gate-token',record.gateToken,'--owner',token]).map(quote).join(' ')],12000,4096);
  if(output.code!==0||output.signal)throw new AppFileOwnershipError('Harmony gate '+mode+' is unconfirmed');parseAppFileGateFrames(output.raw,token,record.toolUid,record.gateIdentity,record.gateToken,mode==='revoke'?'revoked':'drained');
  if(mode==='revoke')await this.revocations.record(this.resource(record),record.gateIdentity,record.gateToken,token,output.raw);
 }
 async files(appId:string,input:AppFileOptions,signal?:AbortSignal){
  this.validate(appId);this.assertQuiescent();const options=AppFileRequest.parse(input),matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));
  if(matches.length!==1)throw new ActionRejectedError('Harmony 文件读取需要先显式 prepareFiles，不会安装工具');const record=matches[0]!,budget=new AppFileBudget(options.timeoutMs,signal),startedAt=new Date().toISOString();let launched=false;
  try{
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);budget.check();record.state='reading';await this.save(record);launched=true;
   const token='files_'+randomUUID().replaceAll('-',''),output=await budget.read((timeout,signal)=>this.capture(['shell','-b',appId,this.tool(record,['./vela-app-files','--root',record.debugCwd+'/'+dataRegion,'--owner',token,
    '--request-b64',Buffer.from(JSON.stringify({...options,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,'--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken]).map(quote).join(' ')],timeout,Math.max(4096,Math.ceil(options.maxBytes*4/3)+16384),signal));
   const frames=parseAppFileFrames(output.raw,token,record.toolUid,options);if(output.code!==0||output.signal)throw new ActionRejectedError('Harmony 文件读取未正常结束');
   await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return validateAppFileCapture({...frames.result,appId,deviceId:this.device.id,source:'harmony-debug-bundle',scope:'el2-base',containerIdentity:record.rootIdentity,helperSha256:record.sha256,
    startedAt,endedAt:new Date().toISOString(),warnings:['仅覆盖官方所选 App EL2 base，其他数据区域未包含。','观察不是原子快照；枚举完成或 changedDuringRead:false 不证明并发场景下事件不存在。']},appId,this.device.id,this.device.platform,options);
  }catch(error){if(launched){try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);}catch(cleanup){throw new AppFileOwnershipError('Harmony read failed and remote revoke is unconfirmed: '+String(cleanup));}}throw error;}
  finally{budget.close();}
 }
 private resource(record:OwnedFiles){return{deviceId:this.device.id,appId:record.appId,platform:'harmony' as const,containerIdentity:record.rootIdentity,helperSha256:record.sha256,resourceId:record.id,uid:record.toolUid};}
 private pullStore(appId:string){return new AppFilePullStore({deviceId:this.device.id,appId,platform:'harmony'});}
 async pullOutcome(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).outcome(transferId);}
 async pendingPulls(appId:string){this.validate(appId);return this.pullStore(appId).pending();}
 async acknowledgePull(appId:string,transferId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.pullStore(appId).acknowledge(transferId,acceptUnknown,owner=>this.confirmMutationQuiescence(owner));}
 async readPullChunk(appId:string,transferId:string,offset:string,maxBytes:number){this.validate(appId);return this.pullStore(appId).readChunk(transferId,offset,maxBytes);}
 async removePullArtifact(appId:string,transferId:string){this.validate(appId);return this.pullStore(appId).removeArtifact(transferId);}
 private ledger(appId:string){return new AppFileMutationLedger({deviceId:this.device.id,appId,platform:'harmony'});}
 async mutationOutcome(appId:string,mutationId:string){this.validate(appId);return this.ledger(appId).outcome(mutationId);}
 async pendingMutations(appId:string){this.validate(appId);return this.ledger(appId).pending();}
 async acknowledgeMutation(appId:string,mutationId:string,acceptUnknown:true){this.validate(appId);this.assertNoPull();return this.ledger(appId).acknowledge(mutationId,acceptUnknown,owner=>this.confirmMutationQuiescence(owner));}
 async confirmMutationQuiescence(owner:AppFileMutationOwner){
  this.validate(owner.appId);if(owner.deviceId!==this.device.id||owner.platform!=='harmony')throw new AppFileOwnershipError('Mutation resource belongs to another device/platform');this.host.assertClosed();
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
  if((await this.pullStore(appId).pending()).length)throw new ActionRejectedError('Unresolved pull must be acknowledged before a new file mutation');
  this.assertQuiescent();const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1)throw new ActionRejectedError('Harmony mutation requires explicit file tool preparation');
  const record=matches[0]!,budget=new AppFileBudget(request.timeoutMs,signal),nativeOwner='files_'+randomUUID().replaceAll('-','');let started:Awaited<ReturnType<AppFileMutationLedger['begin']>>|undefined;
  try{
   const asset=await verifiedAppFileAsset('linux-arm64',budget,true,'mutation');
   if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared mutation helper does not match the admitted manifest');
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);budget.check();
   started=await ledger.begin(request,{...this.resource(record),nativeOwner});if(!started.created)return started.outcome;
   record.state='reading';await this.save(record);budget.check();
   const {mutationId,...nativeRequest}=request;
   const output=await budget.read((timeout,signal)=>this.capture(['shell','-b',appId,this.tool(record,['./vela-app-files','--root',record.debugCwd+'/'+dataRegion,'--owner',nativeOwner,
    '--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(10000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,
    '--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken]).map(quote).join(' ')],timeout,16384,signal));
   if(output.signal)throw new AppFileOwnershipError('Mutation host transport was interrupted');
   let parsed:ReturnType<typeof parseAppFileMutationFrames>|undefined,refused:NativeAppFileMutationRejected|undefined;
   try{parsed=parseAppFileMutationFrames(output.raw,nativeOwner,record.toolUid,request);}catch(error){if(error instanceof NativeAppFileMutationRejected)refused=error;else throw error;}
   if(!refused&&output.code!==0)throw new AppFileOwnershipError('Mutation host transport did not exit normally');
   await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);budget.check();
   return refused?await ledger.reject(request.mutationId,started.ownerToken,refused.nativeCode):await ledger.complete(request.mutationId,started.ownerToken,parsed!.result);
  }catch(error){
   if(started?.created){
    let reason=String(error);try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);}catch(cleanup){reason+='; native revocation unconfirmed: '+String(cleanup);}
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
  if((await budget.read(()=>this.ledger(appId).pending())).length||(await budget.read(()=>store.pending())).length)throw new ActionRejectedError('Unresolved file outcome must be acknowledged before a new pull');
  this.assertQuiescent();const matches=this.records().filter(record=>record.appId===appId&&this.owned.has(record.id));if(matches.length!==1)throw new ActionRejectedError('harmony pull requires explicit file tool preparation');
  const record=matches[0]!,nativeOwner='files_'+randomUUID().replaceAll('-','');let started:Awaited<ReturnType<AppFilePullStore['begin']>>|undefined;
  this.pulling=true;try{
   const asset=await verifiedAppFileAsset('linux-arm64',budget,true,undefined,true);if(asset.sha256!==record.sha256)throw new ActionRejectedError('Prepared pull helper does not match the transfer manifest');
   this.sameRoot(record,await this.root(appId,budget));await this.confirmTool(record,budget);budget.check();started=await store.begin(request,{...this.resource(record),nativeOwner});if(!started.created)return started.outcome;
   record.state='reading';await this.save(record);budget.check();const {transferId,...nativeRequest}=request;
   const outcome=await store.receive(transferId,started.ownerToken,async sink=>{
    const file=await this.transport();budget.check();const captured=await budget.read((timeout,signal)=>this.host.stream(file,['-t',this.device.id,'shell','-b',appId,this.tool(record,['./vela-app-files','--root',record.debugCwd+'/'+dataRegion,'--owner',nativeOwner,
     '--request-b64',Buffer.from(JSON.stringify({...nativeRequest,timeoutMs:Math.max(100,Math.min(600000,timeout))})).toString('base64'),'--root-id',record.rootIdentity,'--gate','gate','--gate-id',record.gateIdentity!,'--gate-token',record.gateToken]).map(quote).join(' ')],timeout,
     stdout=>receiveAppFilePull(stdout,request,{owner:nativeOwner,uid:record.toolUid},sink,signal),signal));return{completion:captured.value,exitCode:captured.code,exitSignal:captured.signal};
   },async binding=>{if(binding.resourceId!==record.id||binding.nativeOwner!==nativeOwner)throw new AppFileOwnershipError('Pull resource binding changed');await this.control(record,'drain');this.sameRoot(record,await this.root(appId,budget));budget.check();record.state='ready';await this.save(record);},()=>budget.check());
   if(outcome.state!=='completed'){record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);}return outcome;
  }catch(error){
   if(started?.created){
    let reason=String(error);try{record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);}catch(cleanup){reason+='; original pull revocation unconfirmed: '+String(cleanup);}
    const retained=await store.outcome(request.transferId);if(retained?.state==='intent')return store.unknown(request.transferId,started.ownerToken,reason);if(retained)return retained;
   }throw error;
  }finally{this.pulling=false;}
 }
 private async remove(record:OwnedFiles){
  if(record.state==='preparing'||!record.gateIdentity)throw new AppFileOwnershipError('Harmony tool preparation is uncertain; delayed writes cannot be excluded, cleanup/handoff blocked');
  const budget=new AppFileBudget(15000);
  try{
   if(record.state!=='cleanup'){await this.confirmTool(record,budget);record.state='revoking';await this.save(record);await this.control(record,'revoke');record.state='cleanup';await this.save(record);}
   const name=directory(record),checks=[['vela-app-files',record.helperIdentity],['gate',record.gateIdentity]].map(([name,id])=>'if [ -e '+quote(name!)+' ] || [ -L '+quote(name!)+' ]; then [ "$(stat -c %u:%d:%i '+quote(name!)+')" = '+quote(id!)+' ] && rm '+quote(name!)+' || exit 1; fi').join('; ');
   const command='cd '+quote(toolBase)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.baseIdentity)+' ] || exit 1; if [ -e '+quote(name)+' ] || [ -L '+quote(name)+' ]; then cd '+quote(name)+' && [ "$(stat -c %u:%d:%i .)" = '+quote(record.directoryIdentity!)+' ] || exit 1; '+checks+'; cd .. && [ "$(stat -c %u:%d:%i .)" = '+quote(record.baseIdentity)+' ] && rmdir '+quote(name)+' || exit 1; fi; printf removed';
   const removed=await budget.read((timeout,signal)=>this.shell(['sh','-c',command],timeout,signal));if(removed!=='removed')throw new AppFileOwnershipError('Harmony tool removal is unconfirmed');await unlink(path.join(this.recordDirectory,record.id+'.json'));this.owned.delete(record.id);
  }catch(error){throw new AppFileOwnershipError('Harmony file cleanup unconfirmed; ownership retained: '+String(error));}finally{budget.close();}
 }
 async release(appId:string){
  this.validate(appId);this.assertNoPull();this.host.assertClosed();const ids:string[]=[];
  for(const record of this.records().filter(record=>record.appId===appId)){if(!this.owned.has(record.id))throw new AppFileOwnershipError('Harmony file tool belongs to another owner');await this.remove(record);ids.push(record.id);}
  return AppFileRelease.parse({protocol:1,appId,deviceId:this.device.id,source:'harmony-debug-bundle',preparationIds:ids,released:true});
 }
 async close(){
  this.assertNoPull();this.host.assertClosed();for(const record of this.records()){
   if(!this.owned.has(record.id)){let dead=false;try{process.kill(record.pid,0);}catch(error:any){dead=error.code==='ESRCH';}if(!dead)throw new AppFileOwnershipError('Another Harmony file owner is live; cleanup blocked');this.owned.add(record.id);}
   await this.remove(record);
  }
 }
}
