import {readFile,writeFile,mkdir} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {z} from 'zod';

const execute=promisify(execFile),hash=(bytes:Uint8Array|string)=>createHash('sha256').update(bytes).digest('hex');
const Supervisor=z.object({kind:z.literal('launchd'),label:z.string().regex(/^dev\.vilox\.proxy(?:\.[a-f0-9]{16})?$/),plist:z.string(),sha256:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
type Execute=(file:string,args:string[])=>Promise<{stdout:string}>;
const xml=(value:string)=>value.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;');

/** Install only after the exact daemon has stopped. No device or CA changes. */
export async function installProxySupervisor(home:string){
 if(process.platform!=='darwin')return{kind:'detached' as const};
 const root=path.join(home,'proxy-service'),label=path.resolve(home)===path.join(os.homedir(),'.vilox')?'dev.vilox.proxy':'dev.vilox.proxy.'+hash(path.resolve(home)).slice(0,16),plist=path.join(os.homedir(),'Library/LaunchAgents',label+'.plist');
 const host="import {serveProxy} from './runtime/node_modules/@vilox/workbench/dist/proxy-daemon.js';\nimport {fileURLToPath} from 'node:url';\nawait serveProxy(fileURLToPath(new URL('../',import.meta.url)));\n";
 await mkdir(path.join(root,'logs'),{recursive:true,mode:0o700});await mkdir(path.dirname(plist),{recursive:true});
 await writeFile(path.join(root,'host.mjs'),host,{mode:0o600});
 const text='<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>'+[
  '<key>Label</key><string>'+label+'</string>',
  '<key>ProgramArguments</key><array><string>'+xml(process.execPath)+'</string><string>'+xml(path.join(root,'host.mjs'))+'</string></array>',
  '<key>WorkingDirectory</key><string>'+xml(root)+'</string>',
  '<key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict><key>ThrottleInterval</key><integer>5</integer><key>ExitTimeOut</key><integer>30</integer><key>ProcessType</key><string>Background</string><key>Umask</key><integer>63</integer>',
  '<key>EnvironmentVariables</key><dict><key>ELECTRON_RUN_AS_NODE</key><string>1</string><key>PATH</key><string>/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin</string></dict>',
  '<key>StandardOutPath</key><string>'+xml(path.join(root,'logs/stdout.log'))+'</string><key>StandardErrorPath</key><string>'+xml(path.join(root,'logs/stderr.log'))+'</string>',
 ].join('')+'</dict></plist>\n';
 await writeFile(plist,text,{mode:0o600});const record=Supervisor.parse({kind:'launchd',label,plist,sha256:hash(text)});await writeFile(path.join(root,'supervisor.json'),JSON.stringify(record)+'\n',{mode:0o600});return record;
}

/** One system start, then the caller awaits the daemon's own readiness receipt. */
export async function startProxySupervisor(home:string,run:Execute=async(file,args)=>execute(file,args,{timeout:15000})):Promise<boolean>{
 let record:z.infer<typeof Supervisor>;try{record=Supervisor.parse(JSON.parse(await readFile(path.join(home,'proxy-service/supervisor.json'),'utf8')));}catch(error:any){if(error.code==='ENOENT')return false;throw error;}
 if(process.platform!=='darwin')throw Error('This proxy installation requires its macOS supervisor');
 if(record.plist!==path.join(os.homedir(),'Library/LaunchAgents',record.label+'.plist')||hash(await readFile(record.plist))!==record.sha256)throw Error('Proxy supervisor configuration changed; inspect before starting');
 const args=JSON.parse((await run('/usr/bin/plutil',['-extract','ProgramArguments','json','-o','-',record.plist])).stdout);
 if(!Array.isArray(args)||args.length!==2||!path.isAbsolute(args[0])||args[1]!==path.join(home,'proxy-service/host.mjs'))throw Error('Proxy supervisor belongs to another installation');
 const domain='gui/'+process.getuid!(),target=domain+'/'+record.label;
 try{await run('/bin/launchctl',['print',target]);}catch(error:any){if(![3,113].includes(error.code))throw error;await run('/bin/launchctl',['bootstrap',domain,record.plist]);return true;}
 await run('/bin/launchctl',['kickstart',target]);return true;
}
