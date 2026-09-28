#!/usr/bin/env node
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {connectDeviceRuntime} from './client.js';
import {startDeviceDaemon} from './daemon.js';
import {executeCliCommand} from './cli-session.js';
import {compileDeviceCommand,commandResult,commandError,renderCommand,type DeviceCommand} from './command.js';

export async function deviceMain(args=process.argv.slice(2)){
 let command:DeviceCommand|undefined,connecting=false;
 try{
  command=await compileDeviceCommand(args);
  if(command.help){console.log(command.help);return;}
  if(command.command==='doctor'||command.command==='install'){
   const {deviceDoctor,prepareAndroidDevice}=await import('./prepare.js');
   const result=command.command==='doctor'?await deviceDoctor(command.params!.platform,command.params!.kind):await prepareAndroidDevice(command.root,command.params!.deviceId);
   console.log(JSON.stringify(result,null,2));if(('ready' in result&&!result.ready)||('status' in result&&result.status==='needs_user_action'))process.exitCode=2;return;
  }
  if(command.command==='daemon'&&command.daemonAction==='start'){
   const daemon=await startDeviceDaemon(command.root);console.error('Vela Device runtime ready: '+daemon.socketPath);
   let closing=false;const close=async()=>{if(closing)return;closing=true;try{await daemon.close();}catch(error){closing=false;console.error(String(error));}};
   process.once('SIGTERM',()=>void close());process.once('SIGINT',()=>void close());return;
  }
  if(command.command==='mcp'){const {serveDeviceMcp}=await import('./device-mcp.js');await serveDeviceMcp(command.root);return;}
  connecting=true;
  const client=await connectDeviceRuntime(command.root,command.daemonAction!=='stop');
  try{const result=commandResult(command,await executeCliCommand(client,command));console.log(renderCommand(result.output,command.format));process.exitCode=result.exitCode;}
  finally{client.close();}
 }catch(error){const result=commandError(command?.command??args[0]??'help',error,connecting);result.output.sessionId=command?.params?.sessionId==='cli-bound-session'?undefined:command?.params?.sessionId;result.output.sessionName=command?.binding?.name;result.output.requestId=command?.params?.requestId;console.log(renderCommand(result.output,command?.format??'json'));process.exitCode=result.exitCode;}
}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url))void deviceMain();

export async function serveDeviceMcp(root:string){return(await import('./device-mcp.js')).serveDeviceMcp(root);}
