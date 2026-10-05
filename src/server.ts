import http from 'node:http';
import path from 'node:path';
import {readFile} from 'node:fs/promises';
import {randomBytes, timingSafeEqual} from 'node:crypto';
import {fileURLToPath} from 'node:url';
import {runtimeIdentity} from './runtime-identity.js';
import {acquireServiceLease} from './service-lease.js';
import {parseExactJSON} from '@vela/wright';
import {operationError} from './errors.js';
import {Service} from './service.js';
import {Store} from './store.js';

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

export async function startServer(root: string, port = 0): Promise<OwnedServer> {
  const store = new Store(root);
  await store.init();
  let releaseLease: () => Promise<void>;
  try { releaseLease = await acquireServiceLease(store); }
  catch (error) { store.close(); throw error; }
  const service = new Service(store);
  const token = randomBytes(32).toString('hex');
  let buildId = '';
  const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../web-dist');
  let address = '';
  let stopping = false;

  const json = (response: http.ServerResponse, status: number, value: unknown) => {
    response.writeHead(status, {'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store'});
    response.end(JSON.stringify(value));
  };
  const authorized = (request: http.IncomingMessage) => {
    const supplied = request.headers.authorization ?? '';
    const expected = `Bearer ${token}`;
    return supplied.length === expected.length && timingSafeEqual(Buffer.from(supplied), Buffer.from(expected));
  };
  const body = async (request: http.IncomingMessage, limit: number) => {
    const chunks: Buffer[] = [];
    let bytes = 0;
    for await (const chunk of request) {
      bytes += chunk.length;
      if (bytes > limit) throw new Error('Request too large');
      chunks.push(chunk);
    }
    return parseExactJSON(Buffer.concat(chunks).toString('utf8'));
  };

  const server = http.createServer(async (request, response) => {
    try {
      if (stopping) { json(response, 503, {error: 'Service shutdown in progress'}); return; }
      if (request.headers.host !== address) { json(response, 403, {error: 'Invalid host'}); return; }
      const origin = request.headers.origin;
      if (origin && origin !== `http://${address}`) { json(response, 403, {error: 'Invalid origin'}); return; }
      const url = new URL(request.url ?? '/', `http://${address}`);
      if ((url.pathname.startsWith('/api/') || url.pathname.startsWith('/artifact/')) && !authorized(request)) {
        json(response, 401, {error: 'Unauthorized'});
        return;
      }
      if (request.method === 'POST' && url.pathname === '/api/call') {
        const value = await body(request, 48 * 1024 * 1024) as {method?: unknown; input?: unknown};
        if (typeof value.method !== 'string') throw new Error('Invalid operation');
        const result = await service.call(value.method, value.input);
        json(response, 200, value.method === 'service.info' ? {...(result as Record<string, unknown>), buildId} : result);
        return;
      }
      if (request.method === 'GET' && url.pathname.startsWith('/artifact/')) {
        const relative = decodeURIComponent(url.pathname.slice('/artifact/'.length));
        if (!/^artifacts\/[A-Za-z0-9_.-]+\/(?:[A-Za-z0-9_.-]+\/)*[A-Za-z0-9_.-]+$/.test(relative)) throw new Error('Invalid artifact path');
        const data = await readFile((await store.ownedArtifact(relative)).path);
        response.writeHead(200, {'Content-Type': mime[path.extname(relative)] ?? 'application/octet-stream', 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff'});
        response.end(data);
        return;
      }
      if (request.method === 'GET') {
        const relative = url.pathname === '/' ? 'index.html' : decodeURIComponent(url.pathname.slice(1));
        const file = path.resolve(webRoot, relative);
        if (file !== webRoot && !file.startsWith(`${webRoot}${path.sep}`)) throw new Error('Invalid asset path');
        try {
          const data = await readFile(file);
          response.writeHead(200, {
            'Content-Type': mime[path.extname(file)] ?? 'application/octet-stream',
            'Content-Security-Policy': "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'",
            'X-Content-Type-Options': 'nosniff',
          });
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
  });
  server.requestTimeout = 3_700_000;
  server.headersTimeout = 10_000;

  let closing: Promise<void> | undefined;
  const close = () => {
    if (closing) return closing;
    const operation = (async () => {
      stopping = true;
      if (server.listening) {
        await new Promise<void>((resolve, reject) => {
          server.close(error => error ? reject(error) : resolve());
          server.closeIdleConnections();
        });
      }
      const cleanupErrors: unknown[] = [];
      try { await store.delete('runtime', 'service'); } catch (error) { cleanupErrors.push(error); }
      try { await service.close(); } catch (error) { cleanupErrors.push(error); }
      if(!cleanupErrors.length)try { await releaseLease(); } catch (error) { cleanupErrors.push(error); }
      if (cleanupErrors.length) throw new AggregateError(cleanupErrors, 'Vela server cleanup failed');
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
      server.listen(port, '127.0.0.1', () => { server.off('error', failure); resolve(); });
    });
    address = `127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`;
    await store.put('runtime', 'service', {url: `http://${address}`, token, pid: process.pid, buildId, startedAt: new Date().toISOString()});
    return {service, server, token, url: `http://${address}`, launchUrl: `http://${address}/#token=${token}`, close};
  } catch (error) {
    try { await close(); } catch (cleanup) { throw new AggregateError([error, cleanup], 'Vela server startup and cleanup failed'); }
    throw error;
  }
}
