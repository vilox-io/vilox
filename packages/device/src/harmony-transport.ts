import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {access} from 'node:fs/promises';
import {constants} from 'node:fs';
import path from 'node:path';
import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
import {ActionRejectedError,UnknownActionOutcomeError} from './errors.js';

const exec=promisify(execFile);
const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'";

export async function hdcPath(){
  const home=process.env.HDC_HOME,executable=process.platform==='win32'?'hdc.exe':'hdc';
  const fromPath=(process.env.PATH??'').split(path.delimiter).filter(Boolean).map(directory=>path.join(directory,executable));
  for(const candidate of [home&&path.join(home,executable),...fromPath,'/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc']){
    if(candidate)try{await access(candidate,constants.X_OK);return candidate;}catch{}
  }
  throw new Error('HDC not found; install DevEco Studio and set HDC_HOME to its toolchains directory or add hdc to PATH');
}

export async function hdc(serial:string,args:string[],timeout=10000,connection?:DeviceConnection,signal?:AbortSignal){
  signal?.throwIfAborted();
  const started=performance.now(),file=await hdcPath(),target=connection?.target??serial;
  if(connection){
    connection=DeviceConnectionSchema.parse(connection);
    if(connection.platform!=='harmony'||connection.deviceId!==serial||connection.backend!=='hdc')throw new ActionRejectedError('Harmony connection belongs to a different device');
    const identity=await exec(file,['-t',target,'shell','bm','get','--udid'],{timeout:Math.min(5000,timeout),maxBuffer:65536});
    const match=/^udid of current device is\s*:\s*\r?\n([A-Fa-f0-9]{64})\s*$/.exec(identity.stdout.trim());
    if(!match||match[1]!.toUpperCase()!==connection.nativeIdentity.value)throw new ActionRejectedError('Harmony endpoint hardware changed; no operation dispatched');
  }else if(/^\d+\.\d+\.\d+\.\d+:\d+$/.test(serial)&&!/^127\.0\.0\.1:/.test(serial))throw new ActionRejectedError('Enroll and verify this Harmony network device before input; no endpoint is a stable identity');
  const remaining=Math.floor(timeout-(performance.now()-started));if(remaining<=0)throw new ActionRejectedError('Harmony identity verification exhausted this request budget; no operation dispatched');
  // Once native mutation begins, await its real result instead of aborting the
  // host client and converting a completed uninstall into an unknown outcome.
  signal?.throwIfAborted();
  const packageMutation=['install','uninstall'].includes(args[0]??'');
  const result=await exec(file,['-t',target,...args],{timeout:remaining,killSignal:'SIGKILL',maxBuffer:12*1024*1024}).catch(error=>{if(packageMutation)throw new UnknownActionOutcomeError('Harmony package operation outcome is unknown; retain its original device/session for inspection',{cause:error});throw error;});
  if(/\[Fail\]/.test(result.stdout)){if(packageMutation)throw new UnknownActionOutcomeError('Harmony package manager did not confirm its result; no replay');throw Error('HDC: '+result.stdout.slice(0,500));}
  return result.stdout;
}

export async function harmonyShell(serial:string,args:string[],timeout=10000,connection?:DeviceConnection){
  try{return await hdc(serial,['shell',args.map(quote).join(' ')],timeout,connection);}
  catch(error){if(!(error instanceof ActionRejectedError)&&(args[0]==='uitest'&&args[1]==='uiInput'||args[0]==='aa'&&['start','force-stop','test'].includes(args[1]??'')))throw new UnknownActionOutcomeError('Harmony native input outcome is unknown; retain the original device/session and inspect its receipt before any new input or recovery',{cause:error});throw error;}
}
