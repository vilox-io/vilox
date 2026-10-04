import {execFile} from 'node:child_process';
import {createHash} from 'node:crypto';
import {constants} from 'node:fs';
import {chmod,copyFile, mkdir, mkdtemp, readFile, realpath, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {promisify} from 'node:util';
import {id, type ArtifactStore, type Project} from '@vela/wright';

const exec=promisify(execFile);
const entries=[
 'bilibili/app/viewunite/v1/viewunite.proto',
 'bilibili/ad/v1/ad.proto',
 'bilibili/app/viewunite/ugcanymodel/model.proto',
 'bilibili/app/viewunite/pgcanymodel/model.proto',
 'bilibili/app/viewunite/pugvanymodel/model.proto',
];
const command=async(file:string,args:string[],cwd?:string)=>(await exec(file,args,{cwd,timeout:120000,maxBuffer:2<<20})).stdout.trim();

export async function discoverGoblinRoot(explicit?:string){
 if(explicit)return realpath(path.resolve(explicit));
 if(process.env.VELA_GOBLIN_ROOT)return realpath(path.resolve(process.env.VELA_GOBLIN_ROOT));
 for(const candidate of ['/opt/homebrew/bin/gcli','/usr/local/bin/gcli']){
  try{const resolved=await realpath(candidate);return path.dirname(resolved);}catch{}
 }
 const executable=await command('which',['gcli']);return path.dirname(await realpath(executable));
}

/** Compile only the playback RPC and its dynamic Any types from a clean local bapis checkout. */
export interface SchemaWorker {
 start(): Promise<unknown>;
 call<T>(route:string, body?:unknown):Promise<T>;
 stop():Promise<void>;
}

export async function importLocalBapis(store:ArtifactStore,project:Project,createWorker:()=>SchemaWorker,rootInput?:string){
 const root=await discoverGoblinRoot(rootInput);
 const bapis=await realpath(path.join(root,'bapis'));
 if(path.dirname(bapis)!==root)throw new Error('Goblin bapis checkout must be inside the selected installation');
 const commit=await command('git',['-C',bapis,'rev-parse','HEAD']);
 if(await command('git',['-C',bapis,'status','--porcelain']))throw new Error('本机 bapis 工作区有未提交改动，不能冻结可靠的协议版本');
 const info=JSON.parse(await readFile(path.join(root,'pb','info.json'),'utf8'));
 if(info.commit!==commit)throw new Error('哥布林 pb 编译产物与 bapis 源码不是同一提交，请先核对版本');
 const protoc=path.join(root,'protoc','protoc');
 const version=await command(protoc,['--version']);
 const temp=await mkdtemp(path.join(os.tmpdir(),'vela-bapis-'));
 let worker:SchemaWorker|undefined;let snapshot:Record<string,unknown>|undefined;let failure:unknown;
 try{
  const generated=path.join(temp,'view-ad.pb');
  await command(protoc,[`--proto_path=${bapis}`,`--proto_path=${path.join(bapis,'third_party')}`,`--descriptor_set_out=${generated}`,'--include_imports',...entries],root);
  const bytes=await readFile(generated);
  if(!bytes.length||bytes.length>128<<20)throw new Error('本地 descriptor 为空或超出大小限制');
  await mkdir(store.file('schemas'),{recursive:true,mode:0o700});
  const fileHash=createHash('sha256').update(bytes).digest('hex');
  const selected=store.file('schemas',`goblin-${fileHash}.pb`);
  try{await copyFile(generated,selected,constants.COPYFILE_EXCL);}catch(e:any){
   if(e.code!=='EEXIST'||!(await readFile(selected)).equals(bytes))throw e;
  }
  await chmod(selected,0o600);
  worker=createWorker();
  await worker.start();
  const validated=await worker.call<{loaded:boolean;hash:string}>('/schema',{path:selected});
  if(!validated.loaded||!validated.hash)throw new Error('Vela 不能加载本机 descriptor');
  snapshot={source:'goblin-local-bapis',root,bapisCommit:commit,protocVersion:version,files:entries,path:selected,hash:validated.hash,fileSha256:fileHash,selectedAt:new Date().toISOString()};
  await store.put('schemas',id('snapshot'),snapshot,true);
  project.schemaPath=selected;
  project.schemaSnapshot={reference:`git:${commit}`,hash:validated.hash,moduleCommits:{bapis:commit},failedModules:{}};
  await store.put('projects',project.id,project);
 }catch(error){failure=error;}
 const cleanupErrors:unknown[]=[];
 try{await worker?.stop();}catch(error){cleanupErrors.push(error);}
 try{await rm(temp,{recursive:true,force:true});}catch(error){cleanupErrors.push(error);}
 if(failure&&cleanupErrors.length)throw new AggregateError([failure,...cleanupErrors],`Local bapis import failed and cleanup was incomplete: ${String(failure)}`);
 if(failure)throw failure;
 if(cleanupErrors.length)throw new AggregateError(cleanupErrors,'Local bapis import cleanup failed');
 return snapshot!;
}
