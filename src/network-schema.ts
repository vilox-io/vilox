import {createHash,randomBytes} from 'node:crypto';
import {lstat,open} from 'node:fs/promises';
import path from 'node:path';
import type {Project} from '@vela/wright';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';
import type {Store} from './store.js';

const MAX_DESCRIPTOR_BYTES=128*1024*1024;
type WorkerFactory=(runId?:string,options?:NetworkWorkerOptions)=>NetworkWorker;

function abortable<T>(task:Promise<T>,signal?:AbortSignal):Promise<T>{
  if(!signal)return task;
  return new Promise((resolve,reject)=>{
    const abort=()=>{signal.removeEventListener('abort',abort);reject(signal.reason??new Error('Network schema preparation cancelled'));};
    task.then(value=>{signal.removeEventListener('abort',abort);resolve(value);},error=>{signal.removeEventListener('abort',abort);reject(error);});
    signal.addEventListener('abort',abort,{once:true});if(signal.aborted)abort();
  });
}

async function readDescriptor(file:string){
  const info=await lstat(file);
  if(!info.isFile()||info.isSymbolicLink()||info.size<1||info.size>MAX_DESCRIPTOR_BYTES)throw new Error('Compiled network descriptor must be a regular file of at most 128 MiB');
  const handle=await open(file,'r');
  try{
    const opened=await handle.stat();if(opened.dev!==info.dev||opened.ino!==info.ino||opened.size!==info.size)throw new Error('Compiled network descriptor changed before reading');
    const bytes=Buffer.alloc(info.size);let offset=0;
    while(offset<bytes.length){const value=await handle.read(bytes,offset,bytes.length-offset,offset);if(!value.bytesRead)throw new Error('Compiled network descriptor was truncated while reading');offset+=value.bytesRead;}
    if((await handle.read(Buffer.alloc(1),0,1,offset)).bytesRead)throw new Error('Compiled network descriptor grew while reading');
    return bytes;
  }finally{await handle.close();}
}

/** Every shared consumer verifies its own immutable graph, even when another
 * location with the same graph already owns the active listener. */
export async function verifyFrozenNetworkSchema(store:Store,descriptorPath:string,expectedHash:string){
  if(!/^[a-f0-9]{64}$/.test(expectedHash)||!path.isAbsolute(descriptorPath))throw new Error('Frozen network schema requires its owned descriptor and SHA-256 graph hash');
  const relative=path.relative(path.resolve(store.root),descriptorPath).split(path.sep).join('/');
  const artifact=await store.ownedArtifact(relative);
  const bytes=await readDescriptor(artifact.path);
  if(createHash('sha256').update(bytes).digest('hex')!==expectedHash)throw new Error('Frozen network descriptor differs from its pinned compiled graph');
}

/** Freeze the complete compiled graph, including imports, before a plan or
 * exploration publishes a configuration snapshot. Source paths never stand in
 * for schema identity. Compilation intents and outputs remain durable evidence,
 * including failed preparations; only the owned Worker needs native cleanup. */
export async function freezeNetworkSchema(store:Store,project:Project,workerFactory:WorkerFactory,signal?:AbortSignal):Promise<Project>{
  signal?.throwIfAborted();const snapshot=structuredClone(project);
  if(!snapshot.schemaPath)return snapshot;
  const owner='network_schema_'+randomBytes(12).toString('hex');
  let worker:NetworkWorker|undefined,result:Project|undefined,failure:unknown,failed=false;
  try{
    worker=workerFactory(owner);
    const intent=await store.blob(owner,'schema-intent.json',JSON.stringify({workerId:worker.id,source:snapshot.schemaPath,provenance:snapshot.schemaSnapshot??null,createdAt:new Date().toISOString()}));
    const directory=path.dirname((await store.ownedArtifact(intent)).path);
    signal?.throwIfAborted();await abortable(worker.start(),signal);signal?.throwIfAborted();
    const destination=path.join(directory,'compiled.pb'),exporting=worker.call<{exported:boolean;hash:string}>('/schema/export',{path:snapshot.schemaPath,destination},signal);
    const exported=await abortable(exporting,signal);signal?.throwIfAborted();
    if(exported.exported!==true||!/^[a-f0-9]{64}$/.test(exported.hash))throw new Error('Schema export did not prove a complete compiled graph');
    const compiled=await store.ownedArtifact(`artifacts/${owner}/compiled.pb`);
    const bytes=await readDescriptor(compiled.path),hash=createHash('sha256').update(bytes).digest('hex');
    if(hash!==exported.hash)throw new Error('Compiled schema export bytes differ from the reported graph hash');
    if(snapshot.schemaSnapshot&&snapshot.schemaSnapshot.hash!==hash)throw new Error('Configured schema provenance hash differs from the compiled graph');
    signal?.throwIfAborted();const artifact=await store.blob(owner,'schema.pb',bytes);signal?.throwIfAborted();
    snapshot.schemaSnapshot={reference:snapshot.schemaSnapshot?.reference??snapshot.schemaPath,hash,moduleCommits:snapshot.schemaSnapshot?.moduleCommits??{},failedModules:snapshot.schemaSnapshot?.failedModules??{}};
    snapshot.schemaPath=store.file(artifact);result=snapshot;
  }catch(error){failure=error;failed=true;}
  const cleanupErrors:unknown[]=[];
  if(worker)try{await worker.stop();}catch(error){cleanupErrors.push(error);}
  if(cleanupErrors.length)throw new AggregateError([...(failed?[failure]:[]),...cleanupErrors],'Network schema preparation failed and owned cleanup remains pending');
  if(failed)throw failure;
  return result!;
}
