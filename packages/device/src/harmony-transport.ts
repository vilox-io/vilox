import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {access} from 'node:fs/promises';

const exec=promisify(execFile);
const quote=(value:string)=>"'"+value.replaceAll("'","'\\''")+"'";

export async function hdcPath(){
  for(const candidate of [process.env.VELA_HDC_PATH,process.env.MTEST_HDC_PATH,'/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc']){
    if(candidate)try{await access(candidate);return candidate;}catch{}
  }
  return 'hdc';
}

export async function hdc(serial:string,args:string[],timeout=10000){
  const result=await exec(await hdcPath(),['-t',serial,...args],{timeout,maxBuffer:12*1024*1024});
  if(/\[Fail\]/.test(result.stdout))throw Error('HDC: '+result.stdout.slice(0,500));
  return result.stdout;
}

export function harmonyShell(serial:string,args:string[],timeout=10000){
  return hdc(serial,['shell',args.map(quote).join(' ')],timeout);
}
