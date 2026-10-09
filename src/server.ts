import http from 'node:http';
import https from 'node:https';
import {createSecureContext} from 'node:tls';
import path from 'node:path';
import {readFile,stat} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {pipeline} from 'node:stream/promises';
import {randomBytes, timingSafeEqual} from 'node:crypto';
import {fileURLToPath} from 'node:url';
import {runtimeIdentity} from './runtime-identity.js';
import {acquireServiceLease} from './service-lease.js';
import {parseExactJSON} from '@vela/wright';
import {operationError} from './errors.js';
import {Service} from './service.js';
import {Store} from './store.js';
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
  close(): Promise<void>;
}

export interface ServerOptions {
  bind?:string;
  publicUrl?:string;
  token?:string;
  tls?:{key:string;cert:string};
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
  const token = options.token??randomBytes(32).toString('hex');
  let buildId = '';
  let published=false;
  const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../web-dist');
  let address = '';
  let stopping = false;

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
      if (stopping) { json(response, 503, {error: 'Service shutdown in progress'}); return; }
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
        const pinned=request.headers['x-vela-runtime'];
        if((pinned!==undefined&&pinned!==buildId)||(options.token&&value.method!=='service.info'&&pinned===undefined)){
          json(response,409,{error:'DeviceHost runtime changed or was not pinned',code:'RUNTIME_CHANGED'});return;
        }
        const result = await service.call(value.method, value.input);
        json(response, 200, value.method === 'service.info' ? {...(result as Record<string, unknown>), buildId} : result);
        return;
      }
      if (request.method === 'GET' && url.pathname.startsWith('/artifact/')) {
        const pinned=request.headers['x-vela-runtime'];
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
  const close = () => {
    if(stopped)return Promise.resolve();
    if (closing) return closing;
    const operation = (async () => {
      stopping = true;
      const serverClosed=server.listening?new Promise<void>((resolve, reject) => {
          server.close(error => error ? reject(error) : resolve());
          server.closeIdleConnections();
        }):Promise.resolve();
      void serverClosed.catch(()=>{});
      const cleanupErrors: unknown[] = [];
      try { await service.close(); } catch (error) { cleanupErrors.push(error); }
      // Native work and ownership drain before transport termination. Requests
      // still uploading have never dispatched; other responses get a bounded
      // flush interval before only this server's remaining sockets are closed.
      for(const request of incomingBodies)request.destroy(new Error('Vela server shut down before request dispatch'));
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
        store.close();
      } catch (error) { cleanupErrors.push(error); }
      if (cleanupErrors.length) throw new AggregateError(cleanupErrors, 'Vela server cleanup failed');
      stopped=true;
    })();
    closing = operation;
    void operation.then(() => { if (closing === operation) closing = undefined; }, () => { if (closing === operation) closing = undefined; });
    return operation;
  };

  try {
    buildId = await runtimeIdentity();
    await service.init();
    await new Promise<void>((resolve, reject) => {
      const failure = (error: Error) => reject(error);
      server.once('error', failure);
      server.listen(port, bind, () => { server.off('error', failure); resolve(); });
    });
    address = publicUrl?.host??`${bind.includes(':')?'['+bind+']':bind}:${(server.address() as import('node:net').AddressInfo).port}`;
    const url=publicUrl?.origin??`${protocol}//${address}`;
    await lease.assertOwned();
    await store.put('runtime', 'service', {url, token, pid: process.pid, buildId, startedAt: new Date().toISOString()});
    published=true;
    return {service, server, token, url, launchUrl: `${url}/#token=${token}`, close};
  } catch (error) {
    try { await close(); } catch (cleanup) { throw new AggregateError([error, cleanup], 'Vela server startup and cleanup failed'); }
    throw error;
  }
}
