import {createHash} from 'node:crypto';
/** Read-only installed APK-set proof. The caller owns the device lease.
 * This is admission-time evidence, not protection from later OS/manual replacement. */
type Shell=(args:string[],timeout?:number)=>Promise<Buffer>;
const bounded=(value:Buffer,max:number)=>{if(value.length>max)throw Error('Installed APK identity output exceeded bound');return value.toString('utf8').trim();};
type ApkProof={appId:string;versionCode:string;versionName:string;lastUpdateTime:string;debuggable:boolean;platform:'android';currentUser:string;packages:{path:string;sha256:string}[];contentIdentity:{algorithm:'sha256';scope:'installed-package-set';digest:string;files:number};source:string;verificationGuard?:{signature:string;stamps:string[]};contentReused:boolean};
export async function androidInstalledApkIdentity(shell:Shell,appId:string,prior?:ApkProof):Promise<ApkProof>{
 if(!/^[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+$/.test(appId))throw Error('Invalid app ID');
 const read=async(args:string[],max=16384)=>bounded(await shell(args,15000),max);
 const user=async()=>{const value=await read(['am','get-current-user'],64);if(!/^(0|[1-9]\d{0,8})$/.test(value))throw Error('Cannot confirm Android current user');return value;};
 const selectedUser=await user();
 const identity=async()=>{
  const dump=await read(['dumpsys','package',appId],1024*1024);
  const unique=(pattern:RegExp,name:string)=>{const values=[...dump.matchAll(pattern)].map(m=>m[1]!.trim());if(values.length!==1||!values[0])throw Error('Cannot confirm installed '+name);return values[0];};
  const versionCode=unique(/^\s*versionCode=(\d+)[^\r\n]*$/gm,'versionCode'),versionName=unique(/^\s*versionName=([^\r\n]+)$/gm,'versionName');
  const lastUpdateTime=unique(/^\s*lastUpdateTime=([^\r\n]+)$/gm,'lastUpdateTime');
  if(!new RegExp('^\\s*User '+selectedUser+':[^\\r\\n]*\\binstalled=true\\b','m').test(dump))throw Error('App is not installed for the explicit current user');
  return{appId,versionCode,versionName,lastUpdateTime,debuggable:/pkgFlags=.*DEBUGGABLE/.test(dump)};
 };
 const apkPaths=async()=>{
  const output=await read(['pm','path','--user',selectedUser,appId]);
  const lines=output.split(/\r?\n/);if(!lines.length||lines.length>128||lines.some(line=>!line.startsWith('package:')))throw Error('Installed APK paths are unavailable');
  const files=lines.map(line=>line.slice(8)).sort();
  if(new Set(files).size!==files.length||files.some(file=>!file.startsWith('/')||file.length>4096||/[\x00-\x20\x7f\\]/.test(file)||file.split('/').some(v=>v==='.'||v==='..')||!file.endsWith('.apk')))throw Error('Installed APK path is ambiguous');
  return files;
 };
 const before=await identity(),files=await apkPaths();
 const fingerprint=async(file:string)=>{const value=await read(['stat','-c','%d:%i:%s:%Y:%Z',file],256);if(!/^\d+:\d+:[1-9]\d*:\d+:\d+$/.test(value))throw Error('Cannot confirm installed APK file stability');return value;};
 const stats=[];for(const file of files)stats.push(await fingerprint(file));
 // Reuse byte hashes only when the complete installed set has fresh inode,
 // size and nanosecond mtime/ctime proof. Coarse timestamps never enable it.
 const precise=async(file:string)=>{const raw=await read(['stat','-c','%d:%i:%s:%y:%z',file],512);return /^\d+:\d+:[1-9]\d*:/.test(raw)&&(raw.match(/\.\d{9} [+-]\d{4}/g)?.length===2)?raw:undefined;};
 const stamps=await Promise.all(files.map(file=>precise(file))),signature=createHash('sha256').update(JSON.stringify({before,selectedUser,files})).digest('hex');
 const guard=stamps.every((stamp):stamp is string=>typeof stamp==='string')?{signature,stamps}:undefined;
 const contentReused=Boolean(guard&&prior?.verificationGuard&&JSON.stringify(guard)===JSON.stringify(prior.verificationGuard));
 const packages=[];
 if(contentReused)packages.push(...prior!.packages);
 else for(const file of files){const output=await read(['sha256sum',file],8192),match=/^([a-fA-F0-9]{64}) [ *](.+)$/.exec(output);if(!match||match[2]!==file)throw Error('Missing or ambiguous installed APK SHA256/path proof');packages.push({path:file,sha256:match[1]!.toLowerCase()});}
 for(const [index,file] of files.entries())if(await fingerprint(file)!==stats[index])throw Error('Installed APK set changed during byte verification');
 if(guard)for(const [index,file] of files.entries())if(await precise(file)!==guard.stamps[index])throw Error('Installed APK set changed during byte verification');
 const after=await identity(),pathsAfter=await apkPaths(),userAfter=await user();
 if(userAfter!==selectedUser||JSON.stringify(files)!==JSON.stringify(pathsAfter)||JSON.stringify(before)!==JSON.stringify(after))throw Error('Installed APK identity changed during byte verification');
 const digest=createHash('sha256').update(JSON.stringify(packages.map(item=>[item.path.slice(item.path.lastIndexOf('/')+1),item.sha256]))).digest('hex');
 return{...before,platform:'android',currentUser:selectedUser,packages,contentIdentity:{algorithm:'sha256' as const,scope:'installed-package-set' as const,digest,files:packages.length},source:'android-installed-package-set',verificationGuard:guard,contentReused};
}
