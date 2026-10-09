import {DatabaseSync} from 'node:sqlite';
import {chmod,lstat,mkdir,realpath,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {bytesHash, canonical, digest, id, parseExactJSON, stringifyExactJSON} from '@vela/wright';
import type {RunEvent} from '@vela/wright';
import {ArtifactPathSchema,isArtifactComponent} from './artifact-path.js';

export {bytesHash, canonical, digest, id};
const VELA_APPLICATION_ID=0x56454c41;

/** One current workspace schema. Metadata lives in SQLite; large evidence stays in owned files. */
export class Store{
  private database?:DatabaseSync;
  constructor(readonly root:string){}
  file(...parts:string[]){const target=path.resolve(this.root,...parts),base=path.resolve(this.root);if(target!==base&&!target.startsWith(base+path.sep))throw Error('Path outside workspace');return target;}
  async init(){
    if(this.database)return;
    await mkdir(this.root,{recursive:true,mode:0o700});
    const databaseFile=this.file('workspace.sqlite'),db=new DatabaseSync(databaseFile);
    await chmod(databaseFile,0o600);
    db.exec('PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;');
    await Promise.all([chmod(databaseFile+'-wal',0o600).catch(()=>{}),chmod(databaseFile+'-shm',0o600).catch(()=>{})]);
    const version=Number((db.prepare('PRAGMA user_version').get() as any).user_version);
    const applicationId=Number((db.prepare('PRAGMA application_id').get() as any).application_id);
    if(version===0&&applicationId===0)db.exec(`
      CREATE TABLE records(kind TEXT NOT NULL,key TEXT NOT NULL,json TEXT NOT NULL,immutable INTEGER NOT NULL DEFAULT 0,updated_at TEXT NOT NULL,PRIMARY KEY(kind,key));
      CREATE TABLE events(sequence INTEGER PRIMARY KEY AUTOINCREMENT,owner_id TEXT NOT NULL,event_id TEXT NOT NULL UNIQUE,at TEXT NOT NULL,type TEXT NOT NULL,json TEXT NOT NULL);
      CREATE INDEX events_owner ON events(owner_id,sequence);
      PRAGMA application_id=${VELA_APPLICATION_ID};
      PRAGMA user_version=1;
    `);
    else if(version!==1||applicationId!==VELA_APPLICATION_ID){db.close();throw Error(`Unsupported workspace identity (application ${applicationId}, schema ${version})`);}
    this.database=db;
  }
  private get db(){if(!this.database)throw Error('Workspace is not initialized');return this.database;}
  async put(kind:string,key:string,value:unknown,immutable=false){
    if(!/^[a-zA-Z0-9_.-]+$/.test(key)||!/^[a-zA-Z0-9_./-]+$/.test(kind))throw Error('Invalid record identity');
    const json=stringifyExactJSON(value),at=new Date().toISOString(),existing=this.db.prepare('SELECT json,immutable FROM records WHERE kind=? AND key=?').get(kind,key) as any;
    if(existing?.immutable){if(existing.json!==json)throw Error(`Immutable ${kind}/${key} already exists with different content`);return;}
    if(immutable&&existing&&existing.json!==json)throw Error(`Cannot replace ${kind}/${key} with an immutable value`);
    this.db.prepare(`INSERT INTO records(kind,key,json,immutable,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(kind,key) DO UPDATE SET json=excluded.json,immutable=excluded.immutable,updated_at=excluded.updated_at`).run(kind,key,json,immutable?1:0,at);
  }
  async get<T>(kind:string,key:string):Promise<T>{
    if(!/^[a-zA-Z0-9_.-]+$/.test(key))throw Error('Invalid record identity');
    const row=this.db.prepare('SELECT json FROM records WHERE kind=? AND key=?').get(kind,key) as any;
    if(!row)throw Object.assign(Error(`Missing ${kind}/${key}`),{code:'ENOENT'});
    return parseExactJSON(row.json) as T;
  }
  async list<T>(kind:string):Promise<T[]>{return(this.db.prepare('SELECT json FROM records WHERE kind=? ORDER BY updated_at DESC,key DESC').all(kind) as any[]).map(row=>parseExactJSON(row.json) as T);}
  async keys(kind:string):Promise<string[]>{return(this.db.prepare('SELECT key FROM records WHERE kind=? ORDER BY key').all(kind) as any[]).map(row=>String(row.key));}
  async delete(kind:string,key:string){
    if(!/^[a-zA-Z0-9_.-]+$/.test(key)||!/^[a-zA-Z0-9_./-]+$/.test(kind))throw Error('Invalid record identity');
    const existing=this.db.prepare('SELECT immutable FROM records WHERE kind=? AND key=?').get(kind,key) as any;
    if(existing?.immutable)throw Error(`Cannot delete immutable ${kind}/${key}`);
    this.db.prepare('DELETE FROM records WHERE kind=? AND key=?').run(kind,key);
  }
  async blob(ownerId:string,name:string,data:string|Uint8Array){
    if(!isArtifactComponent(ownerId)||!isArtifactComponent(name))throw Error('Invalid artifact path');
    const relative=`artifacts/${ownerId}/${name}`;let directory=await realpath(this.root);
    // Inspect each namespace directory before creating descendants. A symlink
    // into other private state must not cause even a directory write there.
    for(const part of ['artifacts',ownerId]){
      directory=path.join(directory,part);
      try{await mkdir(directory,{mode:0o700});}catch(error:any){if(error.code!=='EEXIST')throw error;}
      const info=await lstat(directory);
      if(!info.isDirectory()||info.isSymbolicLink()||await realpath(directory)!==directory)throw Error('Artifact directory is not an owned canonical namespace');
    }
    await writeFile(path.join(directory,name),data,{mode:0o600,flag:'wx'});return relative;
  }
  async ownedArtifact(relative:string){
    ArtifactPathSchema.parse(relative);const parts=relative.split('/');let directory=await realpath(this.root);
    for(const part of parts.slice(0,-1)){
      directory=path.join(directory,part);const info=await lstat(directory);
      if(!info.isDirectory()||info.isSymbolicLink())throw Error('Artifact directory is not an owned canonical namespace');
    }
    const target=path.join(directory,parts.at(-1)!),[resolved,info]=await Promise.all([realpath(target),lstat(target)]);
    if(!info.isFile()||info.isSymbolicLink()||resolved!==target)throw Error('Artifact is not an owned regular file');
    return{path:resolved,size:info.size};
  }
  async readArtifact(relative:string){return readFile((await this.ownedArtifact(relative)).path);}
  async event(ownerId:string,type:string,data:unknown):Promise<RunEvent>{
    const event={id:id('event'),at:new Date().toISOString(),type,data};this.db.prepare('INSERT INTO events(owner_id,event_id,at,type,json) VALUES(?,?,?,?,?)').run(ownerId,event.id,event.at,type,stringifyExactJSON(data));return event;
  }
  async events(ownerId:string):Promise<RunEvent[]>{return(this.db.prepare('SELECT event_id,at,type,json FROM events WHERE owner_id=? ORDER BY sequence').all(ownerId) as any[]).map(row=>({id:row.event_id,at:row.at,type:row.type,data:parseExactJSON(row.json)}));}
  close(){this.database?.close();this.database=undefined;}
}
