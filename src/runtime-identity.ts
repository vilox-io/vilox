import {createHash} from 'node:crypto';
import {readFile,readdir} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

/** Capture once at service startup, so replacing files cannot relabel an old process. */
export async function runtimeIdentity(dist=path.dirname(fileURLToPath(import.meta.url)),nativeFiles:Record<string,string>={
 network:process.env.MTEST_NETWORK_BINARY??path.resolve(dist,'../bin/mtest-network'),
 helper:process.env.MTEST_HELPER_APK??path.resolve(dist,'../bin/mtest-helper.apk'),
},packageDirectories:Record<string,string>={
 cli:path.dirname(fileURLToPath(import.meta.resolve('@vela/cli/oops'))),
 device:path.dirname(fileURLToPath(import.meta.resolve('@vela/device'))),
 wright:path.dirname(fileURLToPath(import.meta.resolve('@vela/wright'))),
}){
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
 for(const name of Object.keys(packageDirectories).sort())await walk(packageDirectories[name]!,`packages/${name}`);
 for(const name of Object.keys(nativeFiles).sort()){
  hash.update('native/'+name+'\0');
  try{hash.update(await readFile(nativeFiles[name]!));}catch(error:any){if(error.code!=='ENOENT')throw error;hash.update('MISSING');}
  hash.update('\0');
 }
 return hash.digest('hex');
}

/** A matching API number does not prove an attached service runs this release. */
export async function assertServiceRuntime(info:{product?:{apiVersion?:number};buildId?:string}){
 if(info?.product?.apiVersion!==4||info.buildId!==await runtimeIdentity())throw Error('Existing workspace service runs a different Vela runtime; finish its work and reconnect before switching releases');
}
