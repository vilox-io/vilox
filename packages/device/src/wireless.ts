import {execFile,spawn} from 'node:child_process';
import {promisify} from 'node:util';
import {readFile,readdir,writeFile,mkdir,rename,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {createHash,randomUUID} from 'node:crypto';
import {z} from 'zod';
import {connectionBinding,saveDeviceConnection,savedDeviceConnections,forgetDeviceConnection} from './device-connection.js';
const exec=promisify(execFile);
const endpoint=z.string().regex(/^(?:\d{1,3}\.){3}\d{1,3}:[1-9]\d{0,4}$/).refine(v=>v.split(':')[0]!.split('.').every(p=>Number(p)<=255)&&Number(v.split(':')[1])<=65535);
export const WirelessInputSchema=z.object({operation:z.enum(['discover','pair','connect','forget']),address:endpoint.optional(),code:z.string().regex(/^\d{6}$/).optional(),deviceId:z.string().regex(/^[A-Za-z0-9_-]{1,128}$/).optional()}).strict();
const record=z.object({id:z.string(),transportId:endpoint,verifiedAt:z.string(),kind:z.literal('android-wireless')}).strict();
const directory=()=>process.env.VILOX_CONNECTION_ROOT??path.join(os.homedir(),'.vilox/device-connections');
const file=(id:string)=>path.join(directory(),createHash('sha256').update(id).digest('hex')+'.json');
export async function wirelessDevices(){try{const rows=await Promise.all((await readdir(directory())).filter(n=>n.endsWith('.json')).map(async n=>record.parse(JSON.parse(await readFile(path.join(directory(),n),'utf8')))));return rows;}catch(error:any){if(error.code==='ENOENT')return [];throw error;}}
export async function wirelessOperation(adb:string,raw:unknown){
 const input=WirelessInputSchema.parse(raw);
 if(input.operation==='discover'){const r=await exec(adb,['mdns','services'],{timeout:10000,maxBuffer:65536});return{services:r.stdout.split('\n').filter(l=>/_adb-tls-(connect|pairing)\._tcp/.test(l)).map(l=>{const p=l.trim().split(/\s+/);return{name:p[0],type:p[1],address:p[2]};}),saved:await wirelessDevices(),systemAuthorizationRequired:true};}
 if(input.operation==='forget'){if(!input.deviceId)throw Error('Choose the exact saved device');const r=record.parse(JSON.parse(await readFile(file(input.deviceId),'utf8')));const serial=(await exec(adb,['-s',r.transportId,'shell','getprop','ro.serialno'],{timeout:5000})).stdout.trim();if(serial!==r.id)throw Error('Endpoint identity changed; no disconnect dispatched');await exec(adb,['disconnect',r.transportId],{timeout:10000});const connection=(await savedDeviceConnections('android')).find(value=>value.deviceId===input.deviceId);if(connection)await forgetDeviceConnection(connection);await rm(file(input.deviceId));return{deviceId:input.deviceId,forgotten:true,systemTrustRevoked:false,nextAction:'Revoke this workstation in Android Wireless debugging to remove system trust.'};}
 if(!input.address)throw Error('Exact wireless endpoint required');
 if(input.operation==='pair'){
  if(!input.code)throw Error('Enter the current six-digit Android pairing code');
  await new Promise<void>((resolve,reject)=>{const child=spawn(adb,['pair',input.address!],{stdio:['pipe','pipe','pipe']}),timer=setTimeout(()=>{child.kill('SIGTERM');reject(Error('Pairing outcome unknown; inspect Android before another attempt'));},20000);let bytes='';child.stdout.on('data',b=>{if(bytes.length<8192)bytes+=b;});child.stderr.resume();child.on('error',reject);child.on('close',code=>{clearTimeout(timer);code===0&&/Successfully paired/i.test(bytes)?resolve():reject(Error('Pairing was not confirmed; check the phone pairing screen'));});child.stdin.end(input.code+'\n');});return{paired:true,address:input.address,connected:false,nextAction:'Connect to the phone connection endpoint, which differs from its pairing port.'};
 }
 if(!input.deviceId)throw Error('Expected hardware serial is required before connecting');
 const inventory=(await exec(adb,['devices'],{timeout:10000})).stdout,preexisting=inventory.split('\n').some(l=>l.startsWith(input.address!+'\t'));
 if(!preexisting){const connected=await exec(adb,['connect',input.address],{timeout:15000,maxBuffer:65536});if(!/connected to/.test(connected.stdout))throw Error('Wireless transport was not confirmed');}
 try{const hardware=(await exec(adb,['-s',input.address,'shell','getprop','ro.serialno'],{timeout:5000})).stdout.trim();if(hardware!==input.deviceId)throw Error('Wireless device identity differs; no device input was sent');await mkdir(directory(),{recursive:true,mode:0o700});const r=record.parse({id:hardware,transportId:input.address,verifiedAt:new Date().toISOString(),kind:'android-wireless'}),connection=connectionBinding({deviceId:hardware,platform:'android',backend:'adb',transport:'network',target:input.address,nativeIdentity:{kind:'android-serial',value:hardware},aliases:[hardware]});await saveDeviceConnection(connection);const temp=file(hardware)+'.'+randomUUID()+'.tmp';await writeFile(temp,JSON.stringify(r)+'\n',{mode:0o600,flag:'wx'});await rename(temp,file(hardware));return{...r,connection,connected:true};}
 catch(error){if(!preexisting)await exec(adb,['disconnect',input.address],{timeout:10000}).catch(()=>{});throw error;}
}
