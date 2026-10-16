import {mkdtemp,readFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {createHash} from 'node:crypto';
import {AppLogRequest,AppLogResult,AppLogBudget,captureLogProcess,decodeAppLogText,type AppLogOptions} from './app-logs.js';
import {ActionRejectedError,UnknownActionOutcomeError} from './errors.js';
import type {DeviceOwnership} from './native-process.js';

/** Launch/stop is explicit. This is App stdout, not historical unified logging. */
export async function captureIosConsole(deviceId:string,appId:string,input:AppLogOptions,signal?:AbortSignal,ownership?:DeviceOwnership){
 const options=AppLogRequest.parse(input);
 if(options.mode!=='follow')throw new ActionRejectedError('iOS console launch requires bounded follow options');
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-ios-console-')),receipt=path.join(directory,'launch.json'),budget=new AppLogBudget(options.timeoutMs,signal);
 let dispatchEntered=false;
 try{
  budget.check();dispatchEntered=true;
  const captured=await budget.read((timeoutMs,signal)=>captureLogProcess('xcrun',['devicectl','device','process','launch','--device',deviceId,'--console','--terminate-existing','--quiet','--json-output',receipt,appId],{...options,timeoutMs},signal,ownership));
  const info=JSON.parse(await readFile(receipt,'utf8'));
  const pid=info.result?.process?.processIdentifier??info.result?.processIdentifier;
  if(info.info?.outcome!=='success'||!Number.isSafeInteger(pid)||pid<=0)throw Error('CoreDevice did not provide the launched App process identity');
  const rawText=decodeAppLogText(captured),lines=rawText.split(/\r?\n/).filter(Boolean);
  const entries=lines.slice(-options.maxEntries).map(text=>({pid,timestamp:captured.endedAt,text}));
  const text=entries.map(entry=>entry.text).join('\n');
  return AppLogResult.parse({appId,pid,source:'ios-coredevice-console',mode:'follow',captureId:options.captureId,durationMs:options.durationMs,startedAt:captured.startedAt,endedAt:captured.endedAt,endReason:captured.endReason,entries,bytes:Buffer.byteLength(text),sha256:createHash('sha256').update(text).digest('hex'),truncated:captured.truncated||lines.length>entries.length||Boolean(rawText&&!rawText.endsWith('\n')),unparsedLines:0,excludedLines:0,complete:false,warnings:['App restarted explicitly; stopping the console forwards termination to that App.','Only stdout is captured; this is not the device unified log.','Entry timestamps mark host capture completion; native per-event timestamps are not available.']});
 }catch(cause){if(dispatchEntered)throw new UnknownActionOutcomeError('iOS console launch or capture could not be confirmed; inspect App state before another restart',{cause});throw cause;}
 finally{budget.close();await rm(directory,{recursive:true,force:true});}
}
