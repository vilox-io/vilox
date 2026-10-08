import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {access} from 'node:fs/promises';
import {constants} from 'node:fs';
import path from 'node:path';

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

export async function hdc(serial:string,args:string[],timeout=10000){
  const result=await exec(await hdcPath(),['-t',serial,...args],{timeout,killSignal:'SIGKILL',maxBuffer:12*1024*1024});
  if(/\[Fail\]/.test(result.stdout))throw Error('HDC: '+result.stdout.slice(0,500));
  return result.stdout;
}

export function harmonyShell(serial:string,args:string[],timeout=10000){
  return hdc(serial,['shell',args.map(quote).join(' ')],timeout);
}
