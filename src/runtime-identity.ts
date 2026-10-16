import {createHash} from 'node:crypto';
import {readFile,readdir,lstat} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {createRequire} from 'node:module';
import {networkBinary,helperApk} from './native-assets.js';
import {nativeAssetsIdentity,nativeAssetsRoot} from '@vilox/device/integration';

/** Capture once at service startup, so replacing files cannot relabel an old process. */
// JS/MJS/CJS covers compiled sources; package.json pins versions and entry
// points; node/wasm/dylib are native binaries that change behaviour without a
// JS edit; vilox-helper.json is a signed capability descriptor the helper APK
// carries. Web-dist assets ship the Workbench UI loaded by the Service and
// participate in the client/server runtime pin.
const SOURCE=/\.(?:js|mjs|cjs)$/;
const RUNTIME_FILE=/(?:\.(?:js|mjs|cjs|node|wasm|dylib|so|dll)$|^package\.json$|^vilox-helper\.json$)/;
export async function runtimeIdentity(dist=path.dirname(fileURLToPath(import.meta.url)),nativeFiles?:Record<string,string>,packageDirectories?:Record<string,string>){
 const shippedAssets=nativeFiles===undefined?await nativeAssetsIdentity():undefined;
 const selectedNativeFiles=nativeFiles??{network:networkBinary(dist),helper:helperApk()};
 const directories:Record<string,string>=packageDirectories??{
  device:path.dirname(fileURLToPath(import.meta.resolve('@vilox/device'))),
  wright:path.dirname(fileURLToPath(import.meta.resolve('@vilox/wright'))),
 };
 if(!packageDirectories)try{directories.profileBilibili=path.dirname(fileURLToPath(import.meta.resolve('@vilox/profile-bilibili')));}catch{}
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
 if(info?.product?.apiVersion!==1||info.buildId!==await runtimeIdentity())throw Error('Existing workspace service runs a different Vilox runtime; finish its work and reconnect before switching releases');
}

/** Every execution checks filesystem identities. Content hashing happens once
 * across a stable inventory; changed files never relabel an already-loaded host. */
export class RuntimeInstallGuard {
 private constructor(private readonly inventory:Map<string,string>){}
 private static async inventory(){
  const result=new Map<string,string>(),dist=path.dirname(fileURLToPath(import.meta.url));
  // ASAR member stats are virtual and may change as Electron populates its
  // caches. Pin the real container and unpacked native files instead.
  const physicalFs=process.versions.electron?createRequire(import.meta.url)('original-fs').promises:{lstat,readdir};
  const physicalVisit=async(file:string)=>{
   if(result.has(file))return;
   let info;try{info=await physicalFs.lstat(file,{bigint:true});}catch(error:any){if(error.code==='ENOENT'){result.set(file,'MISSING');return;}throw error;}
   result.set(file,[info.dev,info.ino,info.size,info.mtimeNs,info.ctimeNs,info.mode].join(':'));
   if(info.isSymbolicLink())throw new Error('Runtime installation inventory contains an unverified symbolic link');
   if(info.isDirectory())for(const entry of (await physicalFs.readdir(file)).sort())await physicalVisit(path.join(file,entry));
  };
  const visit=async(file:string)=>{
   const boundary=file.indexOf('.asar'+path.sep);
   if(boundary>=0){const archive=file.slice(0,boundary+5);await physicalVisit(archive);await physicalVisit(archive+'.unpacked');return;}
   let info;try{info=await lstat(file,{bigint:true});}catch(error:any){if(error.code==='ENOENT'){result.set(file,'MISSING');return;}throw error;}
   result.set(file,[info.dev,info.ino,info.size,info.mtimeNs,info.ctimeNs,info.mode].join(':'));
   if(info.isSymbolicLink())throw new Error('Runtime installation inventory contains an unverified symbolic link');
   if(info.isDirectory())for(const entry of (await readdir(file)).sort()){if(entry==='tests')continue;await visit(path.join(file,entry));}
  };
  for(const directory of [dist,path.resolve(dist,'..','web-dist'),path.resolve(dist,'..','package.json'),path.dirname(fileURLToPath(import.meta.resolve('@vilox/device'))),path.dirname(fileURLToPath(import.meta.resolve('@vilox/wright'))),networkBinary(dist),helperApk(),nativeAssetsRoot()])await visit(directory);
  for(const name of ['@vilox/device','@vilox/wright','@vilox/profile-bilibili'])try{const dir=path.dirname(fileURLToPath(import.meta.resolve(name)));await visit(dir);await visit(path.resolve(dir,'..','package.json'));}catch(error:any){if(error.code!=='ERR_MODULE_NOT_FOUND')throw error;}
  return result;
 }
 static async capture(){const guard=new RuntimeInstallGuard(await this.inventory()),identity=await runtimeIdentity();await guard.assert();return{guard,identity};}
 async assert(){const current=await RuntimeInstallGuard.inventory();if(current.size!==this.inventory.size||[...current].some(([name,stamp])=>this.inventory.get(name)!==stamp))throw Object.assign(new Error('Vilox runtime installation changed; reconnect the owning Service before execution'),{code:'RUNTIME_CHANGED'});}
}
