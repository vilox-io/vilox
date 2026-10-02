import {runtimeIdentity} from './runtime-identity.js';
import {acquireServiceLease} from './service-lease.js';
import {parseExactJSON} from './exact-json.js';
import http from 'node:http';
import path from 'node:path';
import { readFile, stat } from 'node:fs/promises';
import { randomBytes, timingSafeEqual } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { Service } from './service.js';
import { Store } from './store.js';
import {ActionRejectedError} from '@vela/device/integration';
import type {Socket} from 'node:net';
import {Readable} from 'node:stream';
import {pipeline} from 'node:stream/promises';

const mime:Record<string,string>={'.ttf':'font/ttf','.woff2':'font/woff2','.html':'text/html; charset=utf-8','.js':'text/javascript','.css':'text/css','.svg':'image/svg+xml','.png':'image/png','.jpg':'image/jpeg','.json':'application/json','.xml':'text/plain','.log':'text/plain','.mp4':'video/mp4'};
export interface ServerOptions {requestDrainTimeoutMs?:number;}
export interface OwnedServer {service:Service;server:http.Server;token:string;url:string;launchUrl:string;close:()=>Promise<void>;}
/** Startup rejected, but cleanup failed too: the caller must retain and retry this owner. */
export class ServerStartupError extends AggregateError {
  constructor(error:unknown,cleanupError:unknown,readonly cleanup:OwnedServer){
    super([error,cleanupError],`Service startup failed (${String(error)}); cleanup requires retry (${String(cleanupError)})`);
  }
}
export async function startServer(root:string,port=0,options:ServerOptions={}){
  const requestDrainTimeoutMs=options.requestDrainTimeoutMs??5000;
  if(!Number.isFinite(requestDrainTimeoutMs)||requestDrainTimeoutMs<=0)throw new Error('requestDrainTimeoutMs must be a positive finite number');
  const store=new Store(root);await store.init();const releaseLease=await acquireServiceLease(store);
  const service=new Service(store);let buildId='';
  const token=randomBytes(32).toString('hex');let address='';
  const webRoot=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'../web-dist');
  const json=(res:http.ServerResponse,status:number,v:unknown)=>{res.writeHead(status,{'Content-Type':'application/json','Cache-Control':'no-store'});res.end(JSON.stringify(v));};
  let shutdownRequested=false,inFlight=0,drainRequests:(()=>void)|undefined;
  const preconnections=new Set<Socket>();
  const server=http.createServer(async(req,res)=>{
    preconnections.delete(req.socket);
    inFlight++;
    try{
      if(shutdownRequested){json(res,503,{error:'Service shutdown in progress'});return;}
      const origin=req.headers.origin;
      if(req.headers.host!==address||(origin&&origin!==`http://${address}`)){json(res,403,{error:'Invalid request origin'});return;}
      const url=new URL(req.url??'/',`http://${address}`);
      if(url.pathname.startsWith('/api/')||url.pathname.startsWith('/artifact/')){
        const auth=req.headers.authorization??'';const expected='Bearer '+token;
        if(auth.length!==expected.length||!timingSafeEqual(Buffer.from(auth),Buffer.from(expected))){json(res,401,{error:'Unauthorized'});return;}
      }
      if(req.method==='POST'&&url.pathname==='/api/call'){
        const chunks:Buffer[]=[];let total=0;
        for await(const part of req){total+=part.length;if(total>48*1024*1024){json(res,413,{error:'Request too large'});return;}chunks.push(part);}
        const {method,input}=parseExactJSON(Buffer.concat(chunks).toString());
        if(typeof method!=='string')throw new Error('Invalid operation');const result=await service.call(method,input);json(res,200,method==='service.info'?Object.assign({},result,{buildId}):result);return;
      }
      if(req.method==='POST'&&url.pathname==='/api/files/pull/export'){
        const parts:Buffer[]=[];let total=0;for await(const part of req){total+=part.length;if(total>8192){json(res,413,{error:'Export request too large'});return;}parts.push(part);}
        const input=parseExactJSON(Buffer.concat(parts).toString('utf8')),abort=new AbortController(),cancel=()=>{if(!res.writableFinished)abort.abort(Error('Export client disconnected'));};
        res.once('close',cancel);
        try{
          let headers:Record<string,string>|undefined;
          const finalChunk=await service.exportFilePull(input,async(outcome,chunks,signal)=>{
            headers={'Content-Type':'application/octet-stream','Content-Length':outcome.artifact.bytes,'Cache-Control':'no-store','X-Content-Type-Options':'nosniff','X-Vela-Transfer-Id':outcome.request.transferId,'X-Vela-File-Sha256':outcome.artifact.sha256};
            if(outcome.artifact.bytes!=='0')res.writeHead(200,headers);
            // Content-Length readers finish as soon as the last byte arrives.
            // Keep one bounded chunk until the hash, evidence and session owner
            // settle, so a following request never races the export's release.
            let last:Buffer|undefined;
            const preceding=(async function*(){for await(const chunk of chunks){if(last)yield last;last=chunk;}})();
            await pipeline(Readable.from(preceding),res,{signal,end:false});
            return last??Buffer.alloc(0);
          },abort.signal);
          abort.signal.throwIfAborted();
          if(!res.headersSent)res.writeHead(200,headers!);
          res.end(finalChunk);
        }finally{res.removeListener('close',cancel);}return;
      }
      if(req.method==='GET'&&url.pathname.startsWith('/artifact/')){
        const name=decodeURIComponent(url.pathname.slice('/artifact/'.length));
        if(!/^runs\/[a-zA-Z0-9_-]+\/[a-zA-Z0-9_.-]+$/.test(name))throw new Error('Invalid artifact path');
        const data=await readFile(service.store.file(name));res.writeHead(200,{'Content-Type':mime[path.extname(name)]??'application/octet-stream','Cache-Control':'no-store'});res.end(data);return;
      }
      if(req.method==='GET'){
        const relative=url.pathname==='/'?'index.html':decodeURIComponent(url.pathname.slice(1));const f=path.resolve(webRoot,relative);
        if(!f.startsWith(webRoot+path.sep))throw new Error('Invalid asset path');
        try{const data=await readFile(f);res.writeHead(200,{'Content-Type':mime[path.extname(f)]??'application/octet-stream','Content-Security-Policy':"default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'",'X-Content-Type-Options':'nosniff'});res.end(data);}catch(e:any){if(e.code!=='ENOENT')throw e;json(res,404,{error:'Workbench assets are not built. Run npm run build:web.'});}return;
      }
      json(res,404,{error:'Not found'});
    }catch(e:any){if(res.headersSent||res.destroyed)res.destroy(e);else json(res,400,{error:e.message??String(e),...(e instanceof ActionRejectedError?{code:'ACTION_REJECTED',dispatched:false}:{})});}
    finally{inFlight--;if(!inFlight){drainRequests?.();drainRequests=undefined;}}
  });
  server.on('connection',socket=>{preconnections.add(socket);socket.once('close',()=>preconnections.delete(socket));});
  server.requestTimeout=120000;server.headersTimeout=10000;
  let closing:Promise<void>|undefined,serviceClosed=false,leaseReleased=false;
  const close=():Promise<void>=>{
    if(closing)return closing;
    const attempt=(async()=>{
      if(!serviceClosed){
        shutdownRequested=true;
        try{
          if(inFlight)await new Promise<void>((resolve,reject)=>{
            let settled=false;let timer:ReturnType<typeof setTimeout>;
            const drained=()=>{if(settled)return;settled=true;clearTimeout(timer);if(drainRequests===drained)drainRequests=undefined;resolve();};
            drainRequests=drained;
            timer=setTimeout(()=>{if(settled)return;settled=true;if(drainRequests===drained)drainRequests=undefined;reject(new Error(`Timed out waiting ${requestDrainTimeoutMs}ms for ${inFlight} in-flight request(s) to drain; listener and workspace lease are retained`));},requestDrainTimeoutMs);
          });
          await service.close();serviceClosed=true;
        }catch(error){shutdownRequested=false;throw error;}
      }
      if(server.listening){
        await new Promise<void>((resolve,reject)=>{
          server.close(error=>error?reject(error):resolve());
          // Embedded Node 24 does not close accepted sockets with no HTTP request.
          // Requests already admitted remain protected by the drain above.
          for(const socket of preconnections)socket.destroy();
        });
      }
      if(server.listening)throw new Error('HTTP server listener did not confirm close');
      if(!leaseReleased){await releaseLease();leaseReleased=true;}
    })();
    closing=attempt;
    void attempt.then(()=>{if(closing===attempt)closing=undefined;},()=>{if(closing===attempt)closing=undefined;});
    return attempt;
  };
  const owner=():OwnedServer=>({service,server,token,url:`http://${address}`,launchUrl:`http://${address}/#token=${token}`,close});
  try{
    await service.init();
    buildId=await runtimeIdentity();
    await new Promise<void>((resolve,reject)=>{
      const failed=(error:Error)=>reject(error);server.once('error',failed);
      server.listen(port,'127.0.0.1',()=>{server.off('error',failed);resolve();});
    });
    const actual=(server.address() as import('node:net').AddressInfo).port;address=`127.0.0.1:${actual}`;
    await service.store.put('runtime','service',{url:`http://${address}`,token,pid:process.pid});
    return owner();
  }catch(error){
    try{await close();}catch(cleanupError){throw new ServerStartupError(error,cleanupError,owner());}
    throw error;
  }
}
