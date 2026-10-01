import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {randomUUID} from 'node:crypto';
import {harmonyShell,hdc} from './harmony-transport.js';

/** Documented UiTest capture works on the same driver for simulators and phones. */
export async function captureHarmonyArtifact(serial:string,kind:'json'|'png'){
  const remote='/data/local/tmp/vela-'+randomUUID()+'.'+kind;
  const local=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-cli-'));
  const file=path.join(local,'capture.'+kind);
  try{
    const command=kind==='json'?['uitest','dumpLayout','-p',remote]:['uitest','screenCap','-p',remote];
    const output=await harmonyShell(serial,command,15000);
    if(/\[Fail\]|error|failed/i.test(output))throw Error('UiTest '+kind+' capture failed: '+output.slice(0,300));
    await hdc(serial,['file','recv',remote,file],15000);
    const bytes=await readFile(file);
    if(kind==='png'&&(bytes.length<24||bytes.toString('hex',0,8)!=='89504e470d0a1a0a'))throw Error('Invalid Harmony screenshot');
    return bytes;
  }finally{
    await harmonyShell(serial,['rm','-f',remote]).catch(()=>{});
    await rm(local,{recursive:true,force:true});
  }
}
