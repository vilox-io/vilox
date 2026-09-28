#!/usr/bin/env node
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {connectDeviceRuntime} from './client.js';
import {startDeviceDaemon} from './daemon.js';
import {compileDeviceCommand,commandResult,commandError,renderCommand,type DeviceCommand} from './command.js';

export async function deviceMain(args=process.argv.slice(2)){
 let command:DeviceCommand|undefined,connecting=false;
 try{
  command=await compileDeviceCommand(args);
  if(command.help){console.log(command.help);return;}
  if(command.command==='serve'){
   const daemon=await startDeviceDaemon(command.root);console.error('MTest device runtime ready: '+daemon.socketPath);
   let closing=false;const close=async()=>{if(closing)return;closing=true;try{await daemon.close();}catch(error){closing=false;console.error(String(error));}};
   process.once('SIGTERM',()=>void close());process.once('SIGINT',()=>void close());return;
  }
  if(command.command==='mcp'){const {serveDeviceMcp}=await import('./device-mcp.js');await serveDeviceMcp(command.root);return;}
  connecting=true;
  const client=await connectDeviceRuntime(command.root,command.command!=='shutdown');
  try{const result=commandResult(command,await client.call(command.method!,command.params));console.log(renderCommand(result.output,command.format));process.exitCode=result.exitCode;}
  finally{client.close();}
 }catch(error){const result=commandError(command?.command??args[0]??'help',error,connecting);result.output.sessionId=command?.params?.sessionId;result.output.requestId=command?.params?.requestId;console.log(renderCommand(result.output,command?.format??'json'));process.exitCode=result.exitCode;}
}
if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url))void deviceMain();
