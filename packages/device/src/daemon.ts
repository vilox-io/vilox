import net from 'node:net';
import {rpcOperations,isOperation} from './operations.js';
import {RpcRequest,RpcError,rpcFailure,rpcSuccess} from './wire.js';
import os from 'node:os';
import path from 'node:path';
import {chmod,lstat,mkdir,unlink} from 'node:fs/promises';
import {DeviceRuntime,type RuntimeOptions} from './runtime.js';
import {bytesHash} from './identity.js';
import {runtimeProtocolVersion} from './runtime-contract.js';
import {runtimeCapabilities} from './runtime-capabilities.js';

export function deviceSocketPath(root:string){return path.join('/tmp','mtest-device-'+String(process.getuid?.()??'local')+'-'+bytesHash(Buffer.from(path.resolve(root))).slice(0,16),'rpc.sock');}
export interface DeviceDaemon {runtime:DeviceRuntime;socketPath:string;close():Promise<void>}
export interface DeviceDaemonOptions extends RuntimeOptions {idleTimeoutMs?:number}

export async function startDeviceDaemon(root:string,options:DeviceDaemonOptions={}):Promise<DeviceDaemon>{
  const idleTimeoutMs=options.idleTimeoutMs??300000;
  if(!Number.isSafeInteger(idleTimeoutMs)||idleTimeoutMs<0)throw Error('Invalid device daemon idle timeout');
  const runtime=new DeviceRuntime(path.resolve(root),options);
  const socketPath=deviceSocketPath(root),connections=new Set<net.Socket>();
  let closing:Promise<void>|undefined;
  let closeRequested=false;
  let lastActivity=Date.now(),inflight=0,idleTimer:ReturnType<typeof setInterval>|undefined;
  try {
    await runtime.initialize();await mkdir(path.dirname(socketPath),{recursive:true,mode:0o700});await chmod(path.dirname(socketPath),0o700);
    try{const old=await lstat(socketPath);if(!old.isSocket())throw Error('Device socket path is occupied by a non-socket file');await unlink(socketPath);}catch(error:any){if(error.code!=='ENOENT')throw error;}
    const server=net.createServer(socket=>{
      connections.add(socket);socket.setEncoding('utf8');lastActivity=Date.now();let buffer='';
      const pending=new Map<string|number|null,{sessionId?:string;method:string}>();
      const send=(value:unknown)=>{if(!socket.destroyed)socket.write(JSON.stringify(value)+'\n');};
      socket.on('error',()=>{});
      socket.on('close',()=>{
        connections.delete(socket);
        for(const task of pending.values())if(task.sessionId&&['act','batch','wait','webview','logs','files','files_prepare','files_release'].includes(task.method))try{runtime.cancel(task.sessionId);}catch{}
      });
      socket.on('data',chunk=>{
        buffer+=chunk.toString('utf8');if(Buffer.byteLength(buffer)>4*1024*1024){send(rpcFailure(null,new RpcError(-32600,'FRAME_TOO_LARGE','Device request exceeds 4 MB')));socket.destroy();return;}
        let newline:number;
        while((newline=buffer.indexOf('\n'))>=0){const frame=buffer.slice(0,newline);buffer=buffer.slice(newline+1);if(!frame.trim())continue;
          void (async()=>{
            let request:any,registered=false;
            try{
              try{request=JSON.parse(frame);}catch{throw new RpcError(-32700,'PARSE_ERROR','Invalid JSON');}
              const envelope=RpcRequest.safeParse(request);if(!envelope.success)throw new RpcError(-32600,'INVALID_REQUEST','Expected a JSON-RPC 2.0 request with an explicit id');request=envelope.data;
              if(pending.has(request.id))throw new RpcError(-32600,'DUPLICATE_ID','Duplicate in-flight transport ID');
              if(pending.size>=32)throw Error('Too many concurrent device requests');
              if(closeRequested)throw Error('Device runtime is shutting down');
              const {method}=request;
              if(!Object.hasOwn(rpcOperations,method))throw new RpcError(-32601,'METHOD_NOT_FOUND','Unknown method: '+method);
              let params:Record<string,any>;try{params=rpcOperations[method as keyof typeof rpcOperations].schema.parse(request.params===undefined?{}:request.params);}catch{throw new RpcError(-32602,'INVALID_PARAMS','Invalid parameters for '+method);}
              pending.set(request.id,{method,sessionId:typeof params.sessionId==='string'?params.sessionId:undefined});registered=true;inflight++;lastActivity=Date.now();
              let result:unknown;
              if(method==='info')result={protocolVersion:runtimeProtocolVersion,pid:process.pid,root:path.resolve(root),server:{name:'vela-device',version:'0.3.0'},wire:{jsonrpc:'2.0',framing:'ndjson',notifications:false,rpcBatch:false,maxRequestBytes:4*1024*1024},methods:Object.keys(rpcOperations)};
              else if(method==='capabilities')result=runtimeCapabilities();
              else if(method==='list')result=await runtime.listDevices();
              else if(method==='sessions')result=await runtime.listSessions();
              else if(method==='open'){
                const opened=await runtime.open(params);result=opened;
                if(socket.destroyed)await runtime.close(opened.id);
              }
              else if(method==='history')result=await runtime.journal.operations(params.sessionId);
              else if(method==='image')result=await runtime.journal.image(params.sessionId,params.snapshotId);
              else if(method==='logs_cancel')result=runtime.cancelLogs(params.sessionId,params.captureId);
              else if(method==='cancel')result=runtime.cancel(params.sessionId);
              else if(method==='close')result=await runtime.close(params.sessionId);
              else if(isOperation(method))result=await runtime.execute(params.sessionId,params.requestId,method,params.input??{});
              else if(method==='shutdown'){
                closeRequested=true;
                const stopped=await runtime.shutdown(false);
                if(!stopped.closed){closeRequested=false;throw Error('Device sessions could not close; ownership retained: '+stopped.errors.join('; '));}
                result={closing:true,sessionsClosed:true};send(rpcSuccess(request.id,result));setImmediate(()=>void close().catch(()=>{}));return;
              }
              else throw Error('Unknown device method');
              send(rpcSuccess(request.id,result));
            }catch(error:any){send(rpcFailure(request?.id,error));}
            finally{if(registered){pending.delete(request.id);inflight--;lastActivity=Date.now();}}
          })();
        }
      });
    });
    const close=()=>closing??=(async()=>{
      closeRequested=true;
      if(idleTimer)clearInterval(idleTimer);
      const result=await runtime.shutdown(false);
      if(!result.closed){closing=undefined;closeRequested=false;throw Error('Device calls still active; runtime ownership retained: '+result.errors.join('; '));}
      for(const socket of connections)socket.destroy();
      await new Promise<void>(resolve=>server.close(()=>resolve()));
      await runtime.shutdown();
    })();
    await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(socketPath,resolve);});await chmod(socketPath,0o600);
    if(idleTimeoutMs){idleTimer=setInterval(()=>{if(!closeRequested&&!inflight&&!runtime.activeSessionCount&&Date.now()-lastActivity>=idleTimeoutMs)void close().catch(()=>{});},Math.min(1000,Math.max(10,Math.floor(idleTimeoutMs/2))));idleTimer.unref();}
    return{runtime,socketPath,close};
  }catch(error){await runtime.shutdown();throw error;}
}
