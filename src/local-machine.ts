import {createHash} from 'node:crypto';
import {execFile} from 'node:child_process';
import {readFile} from 'node:fs/promises';
import {promisify} from 'node:util';

const exec=promisify(execFile);
let current:Promise<string>|undefined;

/** Hostnames and LAN addresses are display labels, not machine ownership. */
export function parseLocalMachineIdentity(platform:NodeJS.Platform,raw:string){
 let identifier:string;
 if(platform==='darwin'){
  const matches=[...raw.matchAll(/"IOPlatformUUID"\s*=\s*"([0-9a-fA-F-]+)"/g)];
  if(matches.length!==1)throw Error('Local machine hardware identity is missing or ambiguous');identifier=matches[0]![1]!;
 }else if(platform==='linux'||platform==='win32')identifier=raw.trim();
 else throw Error('Local machine ownership is unsupported on '+platform);
 const valid=platform==='linux'?/^[a-fA-F0-9]{32}$/:/^[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$/;
 if(!valid.test(identifier)||/^0+$/.test(identifier.replaceAll('-',''))||/^f+$/i.test(identifier.replaceAll('-','')))throw Error('Local machine identity is invalid');
 return createHash('sha256').update('vilox-local-machine-v1\0'+platform+'\0'+identifier.toLowerCase()).digest('hex');
}

export function localMachineIdentity():Promise<string>{
 const pending=current??=(async()=>{
  const platform=process.platform;
  const raw=platform==='darwin'?(await exec('/usr/sbin/ioreg',['-rd1','-c','IOPlatformExpertDevice'],{timeout:5000,maxBuffer:1024*1024})).stdout:
   platform==='linux'?await readFile('/etc/machine-id','utf8'):
   platform==='win32'?(await exec('powershell.exe',['-NoProfile','-NonInteractive','-Command','(Get-CimInstance Win32_ComputerSystemProduct).UUID'],{timeout:5000,maxBuffer:1024*1024})).stdout:'';
  return parseLocalMachineIdentity(platform,raw);
 })();
 void pending.catch(()=>{if(current===pending)current=undefined;});return pending;
}
