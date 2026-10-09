import {createHash} from 'node:crypto';
import {readFile,readdir} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {networkBinary,helperApk} from './native-assets.js';
import {nativeAssetsIdentity} from '@vela/device/integration';

/** Capture once at service startup, so replacing files cannot relabel an old process. */
// JS/MJS/CJS covers compiled sources; package.json pins versions and entry
// points; node/wasm/dylib are native binaries that change behaviour without a
// JS edit; vela-helper.json is a signed capability descriptor the helper APK
// carries. Web-dist assets ship the Workbench UI loaded by the Service and
// participate in the client/server runtime pin.
const SOURCE=/\.(?:js|mjs|cjs)$/;
const RUNTIME_FILE=/(?:\.(?:js|mjs|cjs|node|wasm|dylib|so|dll)$|^package\.json$|^vela-helper\.json$)/;
export async function runtimeIdentity(dist=path.dirname(fileURLToPath(import.meta.url)),nativeFiles?:Record<string,string>,packageDirectories?:Record<string,string>){
 const shippedAssets=nativeFiles===undefined?await nativeAssetsIdentity():undefined;
 const selectedNativeFiles=nativeFiles??{network:networkBinary(dist),helper:helperApk()};
 const directories:Record<string,string>=packageDirectories??{
  device:path.dirname(fileURLToPath(import.meta.resolve('@vela/device'))),
  wright:path.dirname(fileURLToPath(import.meta.resolve('@vela/wright'))),
 };
 if(!packageDirectories)try{directories.profileBilibili=path.dirname(fileURLToPath(import.meta.resolve('@vela/profile-bilibili')));}catch{}
 const hash=createHash('sha256');
 async function walk(directory:string,pattern:RegExp,relative=''){
  let entries;
  try{entries=await readdir(directory,{withFileTypes:true});}
  catch(error:any){if(error.code==='ENOENT')return;throw error;}
  for(const entry of entries.sort((a,b)=>a.name<b.name?-1:a.name>b.name?1:0)){
   if(!relative&&entry.name==='tests')continue;
   const name=path.posix.join(relative,entry.name),file=path.join(directory,entry.name);
   if(entry.isDirectory())await walk(file,pattern,name);
   else if(entry.isFile()&&pattern.test(entry.name)){hash.update(name+'\0');hash.update(await readFile(file));hash.update('\0');}
  }
 }
 await walk(dist,SOURCE);
 hash.update('product/package.json\0');
 try{hash.update(await readFile(path.resolve(dist,'..','package.json')));}
 catch(error:any){if(error.code!=='ENOENT')throw error;hash.update('MISSING');}
 hash.update('\0');
 for(const name of Object.keys(directories).sort()){
  const pkg=path.join(directories[name]!,'..','package.json');
  try{hash.update(`packages/${name}/package.json\0`);hash.update(await readFile(pkg));hash.update('\0');}
  catch(error:any){if(error.code!=='ENOENT')throw error;}
  await walk(directories[name]!,RUNTIME_FILE,`packages/${name}`);
 }
 const webRoot=path.resolve(dist,'..','web-dist');
 await walk(webRoot,/\.(?:js|mjs|cjs|html|css|json|wasm|svg|png)$/,'web-dist');
 if(shippedAssets){hash.update('native/shipped-assets\0');hash.update(JSON.stringify(shippedAssets));hash.update('\0');}
 for(const name of Object.keys(selectedNativeFiles).sort()){
  hash.update('native/'+name+'\0');
  try{hash.update(await readFile(selectedNativeFiles[name]!));}catch(error:any){if(error.code!=='ENOENT')throw error;hash.update('MISSING');}
  hash.update('\0');
 }
 return hash.digest('hex');
}

/** A matching API number does not prove an attached service runs this release. */
export async function assertServiceRuntime(info:{product?:{apiVersion?:number};buildId?:string}){
 if(info?.product?.apiVersion!==1||info.buildId!==await runtimeIdentity())throw Error('Existing workspace service runs a different Vela runtime; finish its work and reconnect before switching releases');
}
