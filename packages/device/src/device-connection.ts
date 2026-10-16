import {randomUUID,createHash} from 'node:crypto';
import {readFile,readdir,mkdir,open} from 'node:fs/promises';
import {DatabaseSync} from 'node:sqlite';
import path from 'node:path';
import os from 'node:os';
import {ActionRejectedError} from './errors.js';

import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
export {NetworkEndpoint,DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
const root=()=>path.join(process.env.VILOX_CONNECTION_ROOT??path.join(os.homedir(),'.vilox/device-connections'),'bindings');
const key=(platform:string,id:string)=>platform+'-'+createHash('sha256').update(platform+'\0'+id).digest('hex')+'.connection.json';
export function connectionBinding(value:Omit<DeviceConnection,'version'|'generation'|'verifiedAt'>):DeviceConnection{return DeviceConnectionSchema.parse({...value,version:1,generation:randomUUID(),verifiedAt:new Date().toISOString()});}
async function legacyConnections(platform?:DeviceConnection['platform']){
 let names:string[];try{names=await readdir(root());}catch(error:any){if(error.code==='ENOENT')return[];throw error;}
 return Promise.all(names.filter(name=>name.endsWith('.connection.json')&&(!platform||name.startsWith(platform+'-'))).map(async name=>{const record=DeviceConnectionSchema.parse(JSON.parse(await readFile(path.join(root(),name),'utf8')));if(name!==key(record.platform,record.deviceId))throw Error('Connection registry filename differs from identity');return record;}));
}
function decoded(row:any):DeviceConnection{const value=DeviceConnectionSchema.parse(JSON.parse(row.json));if(row.id!==value.deviceId||row.platform!==value.platform||row.native_identity!==value.nativeIdentity.value||row.target!==value.target)throw Error('Connection index differs from its original identity');return value;}
export async function savedDeviceConnections(platform?:DeviceConnection['platform']){
 let database:DatabaseSync;try{database=new DatabaseSync(path.join(root(),'connections.sqlite'),{readOnly:true});}catch(error:any){if(error.code==='ERR_SQLITE_ERROR'&&error.errcode===14){return legacyConnections(platform);}throw error;}
 try{database.exec('PRAGMA busy_timeout=5000');if(!database.prepare("SELECT value FROM metadata WHERE key='initialized'").get())throw Error('Connection registry initialization is pending; no identity inferred');const rows=platform?database.prepare('SELECT * FROM connections WHERE platform=? ORDER BY id').all(platform):database.prepare('SELECT * FROM connections ORDER BY platform,id').all();return rows.map(decoded);}finally{database.close();}
}
async function writableRegistry(){
 await mkdir(root(),{recursive:true,mode:0o700});const legacy=await legacyConnections(),filename=path.join(root(),'connections.sqlite'),handle=await open(filename,'a',0o600);await handle.close();
 const database=new DatabaseSync(filename);try{
  database.exec('PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; CREATE TABLE IF NOT EXISTS metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL); CREATE TABLE IF NOT EXISTS connections(platform TEXT NOT NULL,id TEXT NOT NULL,native_identity TEXT NOT NULL,target TEXT NOT NULL,json TEXT NOT NULL,PRIMARY KEY(platform,id),UNIQUE(platform,native_identity),UNIQUE(platform,target)); CREATE TABLE IF NOT EXISTS aliases(platform TEXT NOT NULL,alias TEXT NOT NULL,id TEXT NOT NULL,PRIMARY KEY(platform,alias),FOREIGN KEY(platform,id) REFERENCES connections(platform,id) ON DELETE CASCADE); BEGIN IMMEDIATE');
  if(!database.prepare("SELECT value FROM metadata WHERE key='initialized'").get()){for(const value of legacy)writeConnection(database,value);database.prepare("INSERT INTO metadata VALUES('initialized','1')").run();}
  database.exec('COMMIT');return database;
 }catch(error){try{database.exec('ROLLBACK');}catch{}database.close();throw error;}
}
function writeConnection(database:DatabaseSync,value:DeviceConnection){
 const previous=database.prepare('SELECT native_identity FROM connections WHERE platform=? AND id=?').get(value.platform,value.deviceId);if(previous&&previous.native_identity!==value.nativeIdentity.value)throw new ActionRejectedError('A stable device identity cannot be replaced by a different native device');
 database.prepare('INSERT INTO connections(platform,id,native_identity,target,json) VALUES(?,?,?,?,?) ON CONFLICT(platform,id) DO UPDATE SET native_identity=excluded.native_identity,target=excluded.target,json=excluded.json').run(value.platform,value.deviceId,value.nativeIdentity.value,value.target,JSON.stringify(value));
 database.prepare('DELETE FROM aliases WHERE platform=? AND id=?').run(value.platform,value.deviceId);const alias=database.prepare('INSERT INTO aliases(platform,alias,id) VALUES(?,?,?)');for(const name of value.aliases)alias.run(value.platform,name,value.deviceId);
}
export async function saveDeviceConnection(raw:DeviceConnection){
 const value=DeviceConnectionSchema.parse(raw),database=await writableRegistry();try{database.exec('BEGIN IMMEDIATE');writeConnection(database,value);database.exec('COMMIT');return value;}catch(error:any){try{database.exec('ROLLBACK');}catch{}if(error.code==='ERR_SQLITE_ERROR'&&(error.errcode&255)===19)throw new ActionRejectedError('This native device or endpoint already belongs to a different saved identity',{cause:error});throw error;}finally{database.close();}
}
export async function forgetDeviceConnection(value:DeviceConnection){
 const database=await writableRegistry();try{database.exec('BEGIN IMMEDIATE');const row=database.prepare('SELECT * FROM connections WHERE platform=? AND id=?').get(value.platform,value.deviceId);if(!row||decoded(row).generation!==value.generation)throw new ActionRejectedError('Connection selection changed; original record retained');database.prepare('DELETE FROM connections WHERE platform=? AND id=?').run(value.platform,value.deviceId);database.exec('COMMIT');}catch(error){try{database.exec('ROLLBACK');}catch{}throw error;}finally{database.close();}
}
export function deviceTransport(device:{id:string;platform:string;transportId?:string;connection?:DeviceConnection}){
 const connection=device.connection?DeviceConnectionSchema.parse(device.connection):undefined;if(!connection)return device.transportId??device.id;
 if(connection.deviceId!==device.id||connection.platform!==device.platform||device.transportId&&device.transportId!==connection.target)throw new ActionRejectedError('Device and frozen transport identities differ');
 return connection.target;
}
export function iosTransportFlag(connection?:DeviceConnection){const selected=connection?DeviceConnectionSchema.parse(connection):undefined;if(selected&&(selected.platform!=='ios'||selected.backend!=='usbmux'))throw new ActionRejectedError('WDA requires an Apple connection');return selected?.transport==='network'?'-n':'-l';}
