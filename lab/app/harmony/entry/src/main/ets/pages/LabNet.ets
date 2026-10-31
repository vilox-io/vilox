import http from '@ohos.net.http';
import webSocket from '@ohos.net.webSocket';

// Lab network client. Every request carries X-Lab-Client and X-Lab-Run.
// Known gaps (see report): gRPC and HTTP/2 prior knowledge are not exposed by
// @ohos.net.http for cleartext; those screens show what the server saw.

export interface NetResult {
  code: number;
  body: string;
}

export function labServer(): string {
  return AppStorage.get<string>('labServer') ?? 'http://127.0.0.1:8787';
}

function headers(json: boolean): Record<string, string> {
  const h: Record<string, string> = {
    'X-Lab-Client': 'harmony',
    'X-Lab-Run': AppStorage.get<string>('labRun') ?? '',
  };
  if (json) { h['Content-Type'] = 'application/json'; }
  return h;
}

export async function labRequest(method: http.RequestMethod, path: string, body?: string,
  h2?: boolean): Promise<NetResult> {
  const client = http.createHttp();
  try {
    const options: http.HttpRequestOptions = {
      method: method,
      header: headers(body !== undefined),
      extraData: body,
      readTimeout: 30000,
      connectTimeout: 10000,
      expectDataType: http.HttpDataType.STRING,
    };
    if (h2 === true) { options.usingProtocol = http.HttpProtocol.HTTP2; }
    const res = await client.request(labServer() + path, options);
    return { code: res.responseCode, body: typeof res.result === 'string' ? res.result : '' };
  } finally {
    client.destroy();
  }
}

export function labGet(path: string, h2?: boolean): Promise<NetResult> {
  return labRequest(http.RequestMethod.GET, path, undefined, h2);
}

export function labPost(path: string, json: string): Promise<NetResult> {
  return labRequest(http.RequestMethod.POST, path, json);
}

// Connects to /api/ws, sends `text`, resolves with the first reply.
export function labWsEcho(text: string): Promise<string> {
  return new Promise<string>((resolve, reject) => {
    const ws = webSocket.createWebSocket();
    const url = labServer().replace(/^http/, 'ws') + '/api/ws';
    ws.on('open', () => { ws.send(text); });
    ws.on('message', (err, value) => {
      if (err) { reject(err); return; }
      resolve(typeof value === 'string' ? value : '');
      ws.close();
    });
    ws.on('error', (err) => { reject(err); });
    ws.connect(url, { header: headers(false) });
  });
}

// Reads /api/sse as one buffered response and returns the tick payloads.
// Streaming per-event updates need http.requestInStream; left for the full port.
export async function labSseTicks(path: string): Promise<string[]> {
  const res = await labGet(path);
  if (res.code !== 200) { throw new Error('HTTP ' + res.code); }
  const ticks: string[] = [];
  let event = 'message';
  for (const line of res.body.split('\n')) {
    if (line.startsWith('event: ')) { event = line.substring(7); }
    else if (line.startsWith('data: ') && event === 'tick') { ticks.push(line.substring(6)); }
    else if (line.length === 0) { event = 'message'; }
  }
  return ticks;
}
