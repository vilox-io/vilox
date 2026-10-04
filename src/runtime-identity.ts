import {createHash} from 'node:crypto';
import {readFile,readdir} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

/** Capture once at service startup, so replacing files cannot relabel an old process. */
export async function runtimeIdentity(dist=path.dirname(fileURLToPath(import.meta.url)),nativeFiles:Record<string,string>={
 network:process.env.VELA_NETWORK_BINARY??path.resolve(dist,'../bin/vela-network'),
 helper:process.env.VELA_HELPER_APK??path.resolve(dist,'../bin/vela-helper.apk'),
},packageDirectories?:Record<string,string>){
 const directories:Record<string,string>=packageDirectories??{
  device:path.dirname(fileURLToPath(import.meta.resolve('@vela/device'))),
  wright:path.dirname(fileURLToPath(import.meta.resolve('@vela/wright'))),
 };
 if(!packageDirectories)try{directories.profileBilibili=path.dirname(fileURLToPath(import.meta.resolve('@vela/profile-bilibili')));}catch{}
 const hash=createHash('sha256');
 async function walk(directory:string,relative=''){
  for(const entry of (await readdir(directory,{withFileTypes:true})).sort((a,b)=>a.name<b.name?-1:a.name>b.name?1:0)){
   if(!relative&&entry.name==='tests')continue;
   const name=path.posix.join(relative,entry.name),file=path.join(directory,entry.name);
   if(entry.isDirectory())await walk(file,name);
   else if(entry.isFile()&&/\.(?:js|mjs|cjs)$/.test(entry.name)){hash.update(name+'\0');hash.update(await readFile(file));hash.update('\0');}
  }
 }
 await walk(dist);
 for(const name of Object.keys(directories).sort())await walk(directories[name]!,`packages/${name}`);
 for(const name of Object.keys(nativeFiles).sort()){
  hash.update('native/'+name+'\0');
  try{hash.update(await readFile(nativeFiles[name]!));}catch(error:any){if(error.code!=='ENOENT')throw error;hash.update('MISSING');}
  hash.update('\0');
 }
 return hash.digest('hex');
}

/** A matching API number does not prove an attached service runs this release. */
export async function assertServiceRuntime(info:{product?:{apiVersion?:number};buildId?:string}){
 if(info?.product?.apiVersion!==1||info.buildId!==await runtimeIdentity())throw Error('Existing workspace service runs a different Vela runtime; finish its work and reconnect before switching releases');
}
