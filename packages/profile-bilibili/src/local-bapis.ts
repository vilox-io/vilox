import {execFile} from 'node:child_process';
import {createHash} from 'node:crypto';
import {constants} from 'node:fs';
import {chmod,copyFile,mkdir,mkdtemp,readFile,readdir,realpath,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {promisify} from 'node:util';
import {id,type ArtifactStore,type Project} from '@vilox/wright';

const exec=promisify(execFile);
const entries=[
 'bilibili/app/viewunite/v1/viewunite.proto',
 'bilibili/ad/v1/ad.proto',
 'bilibili/app/viewunite/ugcanymodel/model.proto',
 'bilibili/app/viewunite/pgcanymodel/model.proto',
 'bilibili/app/viewunite/pugvanymodel/model.proto',
];
const command=async(file:string,args:string[],cwd?:string)=>(await exec(file,args,{cwd,timeout:120000,maxBuffer:2<<20})).stdout.trim();
async function validateSources(directory:string){
 for(const entry of await readdir(directory,{withFileTypes:true})){
  if(entry.isSymbolicLink()||!entry.isFile()&&!entry.isDirectory())throw Error('Frozen bapis sources must contain only regular files and directories');
  if(entry.isDirectory())await validateSources(path.join(directory,entry.name));
 }
}

/** Optional development import from explicit inputs. No tool-installation discovery. */
export interface LocalBapisInput {sourceRoot:string}
export interface SchemaWorker {
 start():Promise<unknown>;
 call<T>(route:string,body?:unknown):Promise<T>;
 stop():Promise<void>;
}

export async function importLocalBapis(store:ArtifactStore,project:Project,createWorker:()=>SchemaWorker,input:LocalBapisInput){
 const sourceRoot=await realpath(path.resolve(input.sourceRoot));
 if(await realpath(await command('git',['-C',sourceRoot,'rev-parse','--show-toplevel']))!==sourceRoot)throw new Error('Select the root of the bapis source repository');
 if(await command('git',['-C',sourceRoot,'status','--porcelain']))throw new Error('bapis source must be clean before freezing');
 const commit=await command('git',['-C',sourceRoot,'rev-parse','HEAD']);
 const temporary=await mkdtemp(path.join(os.tmpdir(),'vilox-bapis-'));
 let worker:SchemaWorker|undefined,snapshot:Record<string,unknown>|undefined,failure:unknown;
 try{
  // Compile an immutable Git export, including transitive imports, rather than
  // mutable source or another application's precompiled protobuf modules.
  const archive=path.join(temporary,'source.tar'),source=path.join(temporary,'source');
  await mkdir(source);
  await command('git',['-C',sourceRoot,'archive','--format=tar','--output='+archive,commit]);
  await command('tar',['-xf',archive,'-C',source]);
  await validateSources(source);
  const generated=path.join(temporary,'view-ad.pb');
  const manifest=path.join(temporary,'sources.json');
  await writeFile(manifest,JSON.stringify({format:'vilox-proto-source',roots:[source,path.join(source,'third_party')],files:entries}),{mode:0o600});
  worker=createWorker();await worker.start();
  const compiled=await worker.call<{exported:boolean;hash:string}>('/schema/export',{path:manifest,destination:generated});
  if(!compiled.exported||!compiled.hash)throw new Error('Vilox could not compile the selected bapis source');
  const bytes=await readFile(generated);
  if(!bytes.length||bytes.length>128<<20)throw new Error('Descriptor is empty or exceeds the size limit');
  const fileSha256=createHash('sha256').update(bytes).digest('hex');
  await mkdir(store.file('schemas'),{recursive:true,mode:0o700});
  const selected=store.file('schemas','bapis-'+fileSha256+'.pb');
  try{await copyFile(generated,selected,constants.COPYFILE_EXCL);}catch(error:any){
   if(error.code!=='EEXIST'||!(await readFile(selected)).equals(bytes))throw error;
  }
  await chmod(selected,0o600);
  const validated=await worker.call<{loaded:boolean;hash:string}>('/schema',{path:selected});
  if(!validated.loaded||validated.hash!==compiled.hash||validated.hash!==fileSha256)throw new Error('Vilox could not load the descriptor');
  snapshot={source:'local-bapis',sourceRoot,bapisCommit:commit,compiler:'vilox-network/protocompile',files:entries,path:selected,hash:validated.hash,fileSha256,selectedAt:new Date().toISOString()};
  await store.put('schemas',id('snapshot'),snapshot,true);
  project.schemaPath=selected;
  project.schemaSnapshot={reference:'git:'+commit,hash:validated.hash,moduleCommits:{bapis:commit},failedModules:{}};
  await store.put('projects',project.id,project);
 }catch(error){failure=error;}
 const cleanupErrors:unknown[]=[];
 try{await worker?.stop();}catch(error){cleanupErrors.push(error);}
 try{await rm(temporary,{recursive:true,force:true});}catch(error){cleanupErrors.push(error);}
 if(failure&&cleanupErrors.length)throw new AggregateError([failure,...cleanupErrors],'bapis import failed and cleanup was incomplete');
 if(failure)throw failure;
 if(cleanupErrors.length)throw new AggregateError(cleanupErrors,'bapis import cleanup failed');
 return snapshot!;
}
