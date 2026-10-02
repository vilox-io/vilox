/** Read-only monolithic installed-APK proof. The caller owns the device lease.
 * This is admission-time evidence, not protection from later OS/manual replacement. */
type Shell=(args:string[],timeout?:number)=>Promise<Buffer>;
const bounded=(value:Buffer,max:number)=>{if(value.length>max)throw Error('Installed APK identity output exceeded bound');return value.toString('utf8').trim();};
export async function androidInstalledApkIdentity(shell:Shell,appId:string){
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
 const apkPath=async()=>{
  const output=await read(['pm','path','--user',selectedUser,appId]);
  const lines=output.split(/\r?\n/);if(lines.length!==1||!lines[0]!.startsWith('package:'))throw Error('Installed APK proof requires exactly one monolithic package path (no splits)');
  const file=lines[0]!.slice(8);
  if(!file.startsWith('/')||file.length>4096||/[\x00-\x20\x7f\\]/.test(file)||file.split('/').some(v=>v==='.'||v==='..')||!file.endsWith('.apk'))throw Error('Installed APK path is ambiguous');
  return file;
 };
 const before=await identity(),file=await apkPath();
 const fingerprint=async()=>{const value=await read(['stat','-c','%d:%i:%s:%Y:%Z',file],256);if(!/^\d+:\d+:[1-9]\d*:\d+:\d+$/.test(value))throw Error('Cannot confirm installed APK file stability');return value;};
 const statBefore=await fingerprint();
 const output=await read(['sha256sum',file],8192),match=/^([a-fA-F0-9]{64}) [ *](.+)$/.exec(output);
 if(!match||match[2]!==file)throw Error('Missing or ambiguous installed APK SHA256/path proof');
 const statAfter=await fingerprint(),pathAfter=await apkPath(),after=await identity(),userAfter=await user();
 if(userAfter!==selectedUser||file!==pathAfter||statBefore!==statAfter||JSON.stringify(before)!==JSON.stringify(after))throw Error('Installed APK identity changed during byte verification');
 return{...before,platform:'android',currentUser:selectedUser,apkPath:file,apkSha256:match[1]!.toLowerCase(),source:'android-installed-monolithic-apk',proof:'installed-apk-sha256'};
}
