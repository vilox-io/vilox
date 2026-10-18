import {DatabaseSync} from 'node:sqlite';
import {chmod,lstat,mkdir,realpath,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {bytesHash, canonical, digest, id, parseExactJSON, stringifyExactJSON} from '@vilox/wright';
import type {RunEvent} from '@vilox/wright';
import {ArtifactPathSchema,isArtifactComponent} from './artifact-path.js';

export {bytesHash, canonical, digest, id};
const VILOX_APPLICATION_ID=0x56494c58;
export interface SummaryPage {
  items: {id:string;[field:string]:unknown}[];
  total:number;
  nextCursor?:string;
}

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
      PRAGMA application_id=${VILOX_APPLICATION_ID};
      PRAGMA user_version=1;
    `);
    else if(version!==1||applicationId!==VILOX_APPLICATION_ID){db.close();throw Error(`Unsupported workspace identity (application ${applicationId}, schema ${version})`);}
    try{db.exec('CREATE INDEX IF NOT EXISTS records_history ON records(kind,updated_at DESC,key DESC);');}
    catch(error){db.close();throw error;}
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
  /** Project scalar metadata in SQLite; history bodies never enter this result. */
  async summaryPage(kind:string,fields:Readonly<Record<string,string>>,options:{limit:number;cursor?:string}):Promise<SummaryPage>{
    if(!Number.isInteger(options.limit)||options.limit<1||options.limit>100)throw new RangeError('History page limit must be between 1 and 100');
    let position:{kind:string;updatedAt:string;key:string}|undefined;
    if(options.cursor){
      try{
        if(options.cursor.length>2048||!/^[A-Za-z0-9_-]+$/.test(options.cursor))throw Error();
        const value=parseExactJSON(Buffer.from(options.cursor,'base64url').toString('utf8')) as any;
        if(!value||Object.keys(value).sort().join(',')!=='key,kind,updatedAt'||value.kind!==kind||typeof value.updatedAt!=='string'||!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/.test(value.updatedAt)||typeof value.key!=='string'||!/^[a-zA-Z0-9_.-]+$/.test(value.key))throw Error();
        position=value;
      }catch{throw Object.assign(Error('History cursor is invalid or belongs to another collection'),{code:'INVALID_INPUT'});}
    }
    const projections=Object.entries(fields).map(([name,field])=>{
      if(!/^[A-Za-z][A-Za-z0-9_]*$/.test(name)||!/^[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)*$/.test(field))throw Error('Invalid history metadata field');
      return `'${name}',CASE WHEN json_type(json,'$.${field}') IN ('text','integer','real','true','false','null') THEN json(json -> '$.${field}') ELSE NULL END`;
    });
    const total=Number((this.db.prepare('SELECT COUNT(*) AS total FROM records WHERE kind=?').get(kind) as any).total);
    const where=position?' AND (updated_at<? OR (updated_at=? AND key<?))':'';
    const parameters=position?[kind,position.updatedAt,position.updatedAt,position.key,options.limit+1]:[kind,options.limit+1];
    const rows=this.db.prepare(`SELECT key,updated_at,json_object(${projections.join(',')}) AS metadata FROM records WHERE kind=?${where} ORDER BY updated_at DESC,key DESC LIMIT ?`).all(...parameters) as {key:string;updated_at:string;metadata:string}[];
    const selected=rows.slice(0,options.limit),last=selected.at(-1);
    const items=selected.map(row=>({id:row.key,...Object.fromEntries(Object.entries(parseExactJSON(row.metadata) as Record<string,unknown>).filter(([,value])=>value!==null))}));
    return{items,total,...(rows.length>options.limit&&last?{nextCursor:Buffer.from(JSON.stringify({kind,updatedAt:last.updated_at,key:last.key})).toString('base64url')}:{})};
  }
  async keys(kind:string):Promise<string[]>{return(this.db.prepare('SELECT key FROM records WHERE kind=? ORDER BY key').all(kind) as any[]).map(row=>String(row.key));}
  /** Search only declared metadata, retaining bodies in SQLite and bounding each response. */
  async searchPage(kind:string,fields:Readonly<Record<string,string>>,options:{query:string;projectId?:string;offset:number;limit:number}) {
    const projections=Object.entries(fields).map(([name,field])=>{
      if(!/^[A-Za-z][A-Za-z0-9_]*$/.test(name)||!/^[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)*$/.test(field))throw Error('Invalid history metadata field');
      return `'${name}',CASE WHEN json_type(json,'$.${field}') IN ('text','integer','real','true','false','null') THEN json(json -> '$.${field}') ELSE NULL END`;
    });
    if(!Number.isInteger(options.offset)||options.offset<0||!Number.isInteger(options.limit)||options.limit<1||options.limit>100)throw Error('Invalid history search page');
    const clauses=['kind=?'],parameters:(string|number)[]=[kind];
    if(options.projectId){clauses.push("json_extract(json,'$.projectId')=?");parameters.push(options.projectId);}
    if(options.query){
      const searchable=Object.entries(fields).filter(([name])=>['name','title','appId','projectId','config'].includes(name)).map(([,field])=>`COALESCE(CAST(json_extract(json,'$.${field}') AS TEXT),'')`);
      clauses.push('('+['key',...searchable].map(expression=>`instr(lower(${expression}),lower(?))>0`).join(' OR ')+')');
      parameters.push(...Array.from({length:searchable.length+1},()=>options.query));
    }
    const where=clauses.join(' AND ');
    const total=Number((this.db.prepare(`SELECT COUNT(*) AS total FROM records WHERE ${where}`).get(...parameters) as {total:number}).total);
    const rows=this.db.prepare(`SELECT key,json_object(${projections.join(',')}) AS metadata FROM records WHERE ${where} ORDER BY updated_at DESC,key DESC LIMIT ? OFFSET ?`).all(...parameters,options.limit,options.offset) as {key:string;metadata:string}[];
    return{total,items:rows.map(row=>({id:row.key,...Object.fromEntries(Object.entries(parseExactJSON(row.metadata) as Record<string,unknown>).filter(([,value])=>value!==null))})),...(options.offset+rows.length<total?{nextOffset:options.offset+rows.length}:{})};
  }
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
