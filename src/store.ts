import {parseExactJSON} from './exact-json.js';
import { mkdir, readFile, writeFile, rename, readdir, appendFile, open, link, unlink } from 'node:fs/promises';
import path from 'node:path';
import { createHash, randomUUID } from 'node:crypto';
import type { RunEvent } from './contracts.js';

export function canonical(value: unknown): string {
  if (value === undefined) throw new Error('Undefined is not a JSON value');
  if (value === null || typeof value !== 'object') return JSON.stringify(value);
  if (Array.isArray(value)) return '[' + value.map(canonical).join(',') + ']';
  return '{' + Object.entries(value).filter(([, v]) => v !== undefined).sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => JSON.stringify(k) + ':' + canonical(v)).join(',') + '}';
}
export const digest = (v: unknown) => createHash('sha256').update(canonical(v)).digest('hex');
export const bytesHash = (v: Uint8Array) => createHash('sha256').update(v).digest('hex');
export const id = (prefix: string) => `${prefix}_${randomUUID().replaceAll('-', '').slice(0, 16)}`;
export class Store {
  constructor(readonly root: string) {}
  file(...parts: string[]) {
    const p = path.resolve(this.root, ...parts);
    if (!p.startsWith(path.resolve(this.root) + path.sep)) throw new Error('Path outside workspace');
    return p;
  }
  async init() { await mkdir(this.root, { recursive: true, mode: 0o700 }); }
  async put(folder: string, key: string, value: unknown, immutable = false) {
    if (!/^[a-zA-Z0-9_.-]+$/.test(key)) throw new Error('Invalid artifact identity');
    const p = this.file(folder, key + '.json');
    await mkdir(path.dirname(p), { recursive: true, mode: 0o700 });
    const data = JSON.stringify(value, null, 2) + '\n';
    if (immutable) {
      // Publish only after the immutable value is fully written. A concurrent
      // reader must never observe an empty or partial new artifact.
      const tmp = p + '.' + randomUUID() + '.tmp';
      const f = await open(tmp, 'wx', 0o600);
      try {
        try { await f.writeFile(data); } finally { await f.close(); }
        await link(tmp, p); // Fails atomically if another writer already owns p.
      } finally { await unlink(tmp).catch(() => {}); }
    } else {
      const tmp = p + '.' + randomUUID() + '.tmp';
      await writeFile(tmp, data, { mode: 0o600 }); await rename(tmp, p);
    }
  }
  async get<T>(folder: string, key: string): Promise<T> {
    if (!/^[a-zA-Z0-9_.-]+$/.test(key)) throw new Error('Invalid artifact identity');
    return parseExactJSON(await readFile(this.file(folder, key + '.json'), 'utf8')) as T;
  }
  async list<T>(folder: string): Promise<T[]> {
    let names: string[];
    try { names = await readdir(this.file(folder)); } catch (e: any) { if (e.code === 'ENOENT') return []; throw e; }
    return Promise.all(names.filter(n => n.endsWith('.json')).sort().reverse().map(n => this.get<T>(folder, n.slice(0, -5))));
  }
  async keys(folder:string):Promise<string[]>{
    try{return (await readdir(this.file(folder))).filter(name=>name.endsWith('.json')).map(name=>name.slice(0,-5)).sort();}
    catch(e:any){if(e.code==='ENOENT')return [];throw e;}
  }
  async blob(runId: string, name: string, data: string | Uint8Array): Promise<string> {
    if (!/^[a-zA-Z0-9_.-]+$/.test(runId) || !/^[a-zA-Z0-9_.-]+$/.test(name)) throw new Error('Invalid artifact path');
    const relative = `runs/${runId}/${name}`; const p = this.file(relative);
    await mkdir(path.dirname(p), { recursive: true, mode: 0o700 });
    await writeFile(p, data, { mode: 0o600, flag: 'wx' }); return relative;
  }
  async event(runId: string, type: string, data: unknown): Promise<RunEvent> {
    const event = { id: id('ev'), at: new Date().toISOString(), type, data };
    const p = this.file('runs', runId, 'events.jsonl');
    await mkdir(path.dirname(p), { recursive: true, mode: 0o700 });
    await appendFile(p, JSON.stringify(event) + '\n', { mode: 0o600 }); return event;
  }
  async events(runId: string): Promise<RunEvent[]> {
    try { return (await readFile(this.file('runs', runId, 'events.jsonl'), 'utf8')).trim().split('\n').filter(Boolean).map(s => parseExactJSON(s)); }
    catch (e: any) { if (e.code === 'ENOENT') return []; throw e; }
  }
}
