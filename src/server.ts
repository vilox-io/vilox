import http from 'node:http';
import https from 'node:https';
import {createSecureContext} from 'node:tls';
import path from 'node:path';
import {readFile,stat} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {pipeline} from 'node:stream/promises';
import {randomBytes, timingSafeEqual} from 'node:crypto';
import {z} from 'zod';
import {fileURLToPath} from 'node:url';
import {runtimeIdentity} from './runtime-identity.js';
import {acquireServiceLease} from './service-lease.js';
import {parseExactJSON} from '@vilox/wright';
import {operationError} from './errors.js';
import {Service} from './service.js';
import {Store,id} from './store.js';
import {ArtifactPathSchema} from './artifact-path.js';

const mime: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.json': 'application/json',
  '.xml': 'text/plain; charset=utf-8',
  '.log': 'text/plain; charset=utf-8',
  '.mp4': 'video/mp4',
};

export interface OwnedServer {
  service: Service;
  server: http.Server;
  token: string;
  url: string;
  launchUrl: string;
  closed:Promise<void>;
  close(reason?:string): Promise<void>;
}

export interface WorkspaceOwnerIdentity {
  id:string;pid:number;workspace:string;startedAt:string;
  mode:'managed'|'host'|'embedded';creatorPid?:number;runtime?:string;serviceId?:string;
}
export interface ServiceStopRecord {
  id:string;owner:WorkspaceOwnerIdentity;reason:string;requestedAt:string;
  state:'accepted'|'stopping'|'stopped'|'cleanup_failed';completedAt?:string;error?:string;leaseReleased?:boolean;
}
export interface ServerOptions {
  bind?:string;
  publicUrl?:string;
  token?:string;
  tls?:{key:string;cert:string};
  lifecycle?:WorkspaceOwnerIdentity['mode'];
  creatorPid?:number;
}

export async function startServer(root: string, port = 0, options:ServerOptions={}): Promise<OwnedServer> {
  const bind=options.bind??'127.0.0.1',loopback=['127.0.0.1','::1','localhost'].includes(bind);
  if(!loopback&&(!options.tls||!options.token||!options.publicUrl))throw new Error('A public DeviceHost requires TLS, an explicit token and publicUrl');
  if(options.token!==undefined&&(options.token.length<32||options.token.length>512||!/^[\x21-\x7e]+$/.test(options.token)))throw new Error('DeviceHost token must contain 32–512 printable ASCII characters');
  const publicUrl=options.publicUrl?new URL(options.publicUrl):undefined;
  const protocol=options.tls?'https:':'http:';
  if(publicUrl&&(publicUrl.protocol!==protocol||publicUrl.username||publicUrl.password||publicUrl.search||publicUrl.hash||publicUrl.pathname!=='/'))throw new Error('DeviceHost publicUrl must be a root URL matching its TLS configuration');
  const tls=options.tls?{key:await readFile(options.tls.key),cert:await readFile(options.tls.cert)}:undefined;
  if(tls)createSecureContext(tls);
  const store = new Store(root);
  let lease:Awaited<ReturnType<typeof acquireServiceLease>>;
  try { lease = await acquireServiceLease(store); }
  catch (error) { store.close(); throw error; }
  const service = new Service(store);
  const owner:WorkspaceOwnerIdentity={id:lease.id,pid:process.pid,workspace:path.resolve(root),startedAt:new Date().toISOString(),mode:options.lifecycle??'embedded',...(options.creatorPid?{creatorPid:options.creatorPid}:{})};
  const token = options.token??randomBytes(32).toString('hex');
  let buildId = '';
  let published=false;
  const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../web-dist');
  let address = '';
  let stopping = false;
  let didClose!:()=>void;
  const closed=new Promise<void>(resolve=>{didClose=resolve;});
  let requestedStop:ServiceStopRecord|undefined;
  const controlMethods=new Set(['service.info','service.stop','workspace.overview','workspace.state','cleanup.retry']);
  const aborted=(error:Error,origin:string)=>{
    const cause={reason:'uncaught_exception',origin,error:error.message};
    // Monitor records the fatal cause without intercepting Node's exit or
    // treating an interrupted owner as native cleanup proof.
    void store.put('service-owners',owner.id,{owner,state:'interrupted',cause}).catch(()=>{});
    void store.event(owner.id,'service_owner_aborted',{owner,...cause,cleanupConfirmed:false}).catch(()=>{});
  };

  const headers = (value: http.OutgoingHttpHeaders) => ({...value, ...(stopping ? {Connection: 'close'} : {})});
  const json = (response: http.ServerResponse, status: number, value: unknown) => {
    response.writeHead(status, headers({'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store'}));
    response.end(JSON.stringify(value));
  };
  const authorized = (request: http.IncomingMessage) => {
    const supplied = request.headers.authorization ?? '';
    const expected = `Bearer ${token}`;
    const suppliedBytes=Buffer.from(supplied),expectedBytes=Buffer.from(expected);
    return suppliedBytes.length === expectedBytes.length && timingSafeEqual(suppliedBytes, expectedBytes);
  };
  const incomingBodies=new Set<http.IncomingMessage>();
  const body = async (request: http.IncomingMessage, limit: number) => {
    const chunks: Buffer[] = [];
    let bytes = 0;
    incomingBodies.add(request);
    try{for await (const chunk of request) {
        bytes += chunk.length;
        if (bytes > limit) throw new Error('Request too large');
        chunks.push(chunk);
      }}finally{incomingBodies.delete(request);}
    return parseExactJSON(Buffer.concat(chunks).toString('utf8'));
  };

  const handler:http.RequestListener = async (request, response) => {
    try {
      if (request.headers.host !== address) { json(response, 403, {error: 'Invalid host'}); return; }
      const origin = request.headers.origin;
      if (origin && origin !== `${protocol}//${address}`) { json(response, 403, {error: 'Invalid origin'}); return; }
      const url = new URL(request.url ?? '/', `${protocol}//${address}`);
      if ((url.pathname.startsWith('/api/') || url.pathname.startsWith('/artifact/')) && !authorized(request)) {
        json(response, 401, {error: 'Unauthorized'});
        return;
      }
      if (request.method === 'POST' && url.pathname === '/api/call') {
        const value = await body(request, 48 * 1024 * 1024) as {method?: unknown; input?: unknown};
        if (typeof value.method !== 'string') throw new Error('Invalid operation');
        const pinned=request.headers['x-vilox-runtime'];
        if((pinned!==undefined&&pinned!==buildId)||(options.token&&value.method!=='service.info'&&pinned===undefined)||(value.method==='service.stop'&&pinned!==buildId)){
          json(response,409,{error:'DeviceHost runtime changed or was not pinned',code:'RUNTIME_CHANGED'});return;
        }
        if(stopping&&!controlMethods.has(value.method)){json(response,503,{error:'Service shutdown in progress; inspect its stop receipt and retained cleanup'});return;}
        if(value.method==='service.stop'){
          const input=z.object({ownerId:z.string().min(1),requestId:z.string().regex(/^service_stop_[a-f0-9]{16}$/)}).strict().parse(value.input);
          if(input.ownerId!==owner.id){json(response,409,{error:'Workspace owner changed; no stop was dispatched',code:'OWNER_CHANGED'});return;}
          if(requestedStop){json(response,409,{error:'A service stop is already in progress',requestId:requestedStop.id});return;}
          const stop:ServiceStopRecord={id:input.requestId,owner:{...owner},reason:'service.stop',requestedAt:new Date().toISOString(),state:'accepted'};
          requestedStop=stop;
          try{
            let previous:ServiceStopRecord|undefined;
            try{previous=await store.get('service-stop-requests',stop.id);}catch(error:any){if(error.code!=='ENOENT')throw error;}
            if(previous){
              requestedStop=undefined;
              if(previous.owner.id!==owner.id){json(response,409,{error:'Stop request belongs to another owner; no stop was dispatched'});return;}
              json(response,202,{accepted:true,ownerId:owner.id,requestId:previous.id,state:previous.state});return;
            }
            await store.put('service-stop-requests',stop.id,stop);await store.event(owner.id,'service_stop_requested',{requestId:stop.id,owner,reason:stop.reason});
          }
          catch(error){requestedStop=undefined;throw error;}
          json(response,202,{accepted:true,ownerId:owner.id,requestId:stop.id});
          setImmediate(()=>{void close(stop.reason).catch(()=>{});});
          return;
        }
        const result = value.method==='service.info'?service.info:stopping&&value.method==='workspace.overview'?await service.overview(value.input):stopping&&value.method==='workspace.state'?await service.state():await service.call(value.method, value.input);
        json(response, 200, value.method === 'service.info' ? {...(result as Record<string, unknown>), buildId,owner} : result);
        return;
      }
      if(stopping){json(response,503,{error:'Service shutdown in progress'});return;}
      if (request.method === 'GET' && url.pathname.startsWith('/artifact/')) {
        const pinned=request.headers['x-vilox-runtime'];
        if(pinned!==undefined&&pinned!==buildId){json(response,409,{error:'DeviceHost runtime changed',code:'RUNTIME_CHANGED'});return;}
        const relative = decodeURIComponent(url.pathname.slice('/artifact/'.length));
        ArtifactPathSchema.parse(relative);
        const owned = await store.ownedArtifact(relative);
        const info = await stat(owned.path);
        // Videos and bundle traces can be large; buffering an entire artifact
        // into memory per request bricks the Service once a few runs land in
        // parallel. Stream from disk with a hard upper cap and let the pipeline
        // tear down the socket if the client aborts.
        if (info.size > 512 * 1024 * 1024) { json(response, 413, {error: 'Artifact exceeds the 512 MiB transport limit'}); return; }
        response.writeHead(200, headers({'Content-Type': mime[path.extname(relative)] ?? 'application/octet-stream', 'Content-Length': String(info.size), 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff'}));
        try { await pipeline(createReadStream(owned.path), response); }
        catch (error: any) { if (error?.code !== 'ERR_STREAM_PREMATURE_CLOSE') throw error; }
        return;
      }
      if (request.method === 'GET') {
        const relative = url.pathname === '/' ? 'index.html' : decodeURIComponent(url.pathname.slice(1));
        const file = path.resolve(webRoot, relative);
        if (file !== webRoot && !file.startsWith(`${webRoot}${path.sep}`)) throw new Error('Invalid asset path');
        try {
          const data = await readFile(file);
          response.writeHead(200, headers({
            'Content-Type': mime[path.extname(file)] ?? 'application/octet-stream',
            'Content-Security-Policy': "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'",
            'X-Content-Type-Options': 'nosniff',
          }));
          response.end(data);
        } catch (error: any) {
          if (error.code !== 'ENOENT') throw error;
          json(response, 404, {error: 'Workbench assets are not built'});
        }
        return;
      }
      json(response, 404, {error: 'Not found'});
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      if (response.headersSent || response.destroyed) response.destroy(error instanceof Error ? error : undefined);
      else json(response, message === 'Request too large' ? 413 : 400, {error:message,...operationError(error)});
    }
  };
  const server = tls?https.createServer(tls,handler):http.createServer(handler);
  server.requestTimeout = 3_700_000;
  server.headersTimeout = 10_000;

  let closing: Promise<void> | undefined;
  let stopped=false;
  const close = (reason='explicit-close') => {
    if(stopped)return Promise.resolve();
    if (closing) return closing;
    const stop:ServiceStopRecord=requestedStop??{id:id('service_stop'),owner:{...owner},reason,requestedAt:new Date().toISOString(),state:'accepted'};
    requestedStop=stop;
    const operation = (async () => {
      stopping = true;
      const cleanupErrors: unknown[] = [];
      try{await store.put('service-stop-requests',stop.id,{...stop,state:'stopping'});await store.put('service-owners',owner.id,{owner,state:'stopping',stopId:stop.id});await store.event(owner.id,'service_owner_stopping',{owner,requestId:stop.id,reason:stop.reason});}catch(error){cleanupErrors.push(error);}
      try { await service.close(); } catch (error) { cleanupErrors.push(error); }
      // Keep the control listener and exclusion when native cleanup fails. A
      // separate, explicit cleanup/stop request can inspect and settle this owner.
      if(cleanupErrors.length){
        const error=new AggregateError(cleanupErrors,'Vilox server cleanup failed');
        await store.put('service-stop-requests',stop.id,{...stop,state:'cleanup_failed',error:[error.message,...cleanupErrors.map(String)].join('; '),completedAt:new Date().toISOString(),leaseReleased:false});
        await store.put('service-owners',owner.id,{owner,state:'cleanup_failed',stopId:stop.id,error:error.message});
        await store.event(owner.id,'service_owner_stop_failed',{owner,requestId:stop.id,reason:stop.reason,errors:cleanupErrors.map(String)});
        throw error;
      }
      const serverClosed=server.listening?new Promise<void>((resolve, reject) => {
          server.close(error => error ? reject(error) : resolve());server.closeIdleConnections();
        }):Promise.resolve();
      void serverClosed.catch(()=>{});
      // Native work and ownership drain before transport termination. Requests
      // still uploading have never dispatched; other responses get a bounded
      // flush interval before only this server's remaining sockets are closed.
      for(const request of incomingBodies)request.destroy(new Error('Vilox server shut down before request dispatch'));
      server.closeIdleConnections();
      const transportGrace=setTimeout(()=>server.closeAllConnections(),1000);transportGrace.unref();
      try { await serverClosed; } catch (error) { cleanupErrors.push(error); }
      finally{clearTimeout(transportGrace);}
      // Store and workspace exclusion belong to this host, not Service. Retain
      // both on partial cleanup so retry can settle the same owned resources.
      if(!cleanupErrors.length)try {
        await lease.assertOwned();
        if(published){
          const endpoint=await store.get<{pid:number;token:string}>('runtime','service');
          if(endpoint.pid!==process.pid||endpoint.token!==token)throw new Error('Workspace endpoint belongs to a different service; preserved');
          await store.delete('runtime','service');published=false;
        }
        await lease.release();
        await store.put('service-stop-requests',stop.id,{...stop,state:'stopped',completedAt:new Date().toISOString(),leaseReleased:true});
        await store.put('service-owners',owner.id,{owner,state:'stopped',stopId:stop.id,completedAt:new Date().toISOString()});
        await store.event(owner.id,'service_owner_stopped',{owner,requestId:stop.id,reason:stop.reason,proof:'service_cleanup_and_lease_release_completed'});
        process.off('uncaughtExceptionMonitor',aborted);
        store.close();
      } catch (error) { cleanupErrors.push(error); }
      if (cleanupErrors.length) throw new AggregateError(cleanupErrors, 'Vilox server cleanup failed');
      stopped=true;
      didClose();
    })();
    closing = operation;
    void operation.then(() => { if (closing === operation) {closing = undefined;requestedStop=undefined;} }, () => { if (closing === operation) {closing = undefined;requestedStop=undefined;} });
    return operation;
  };

  try {
    buildId = await runtimeIdentity();
    owner.runtime=buildId;
    await store.init();
    await store.put('service-owners',owner.id,{owner,state:'starting'});
    await store.event(owner.id,'service_owner_starting',{owner});
    await service.init();
    owner.serviceId=service.ownerIdentity.serviceId;
    owner.workspace=service.ownerIdentity.workspace;
    await new Promise<void>((resolve, reject) => {
      const failure = (error: Error) => reject(error);
      server.once('error', failure);
      server.listen(port, bind, () => { server.off('error', failure); resolve(); });
    });
    address = publicUrl?.host??`${bind.includes(':')?'['+bind+']':bind}:${(server.address() as import('node:net').AddressInfo).port}`;
    const url=publicUrl?.origin??`${protocol}//${address}`;
    await lease.assertOwned();
    await store.put('runtime', 'service', {url, token, pid: process.pid, buildId, startedAt: owner.startedAt,owner});
    published=true;
    await store.put('service-owners',owner.id,{owner,state:'running',url});
    await store.event(owner.id,'service_owner_started',{owner,url});
    if(owner.mode!=='embedded')process.on('uncaughtExceptionMonitor',aborted);
    return {service, server, token, url, launchUrl: `${url}/#token=${token}`,closed, close};
  } catch (error) {
    try{await store.event(owner.id,'service_owner_start_failed',{owner,error:String(error)});}catch{}
    try { await close('startup-failed'); } catch (cleanup) { throw new AggregateError([error, cleanup], 'Vilox server startup and cleanup failed'); }
    throw error;
  }
}
