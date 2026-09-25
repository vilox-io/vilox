import {AndroidTreeReader} from './android-tree.js';
import { execFile, spawn, type ChildProcess } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdir, open, readFile, unlink, access, stat, chmod } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { XMLParser } from 'fast-xml-parser';
import { ActionSchema, type Action, type Device, type Element, type Observation } from './contracts.js';
import { bytesHash, id, Store } from './store.js';

const exec = promisify(execFile);
const quote = (s: string) => "'" + s.replaceAll("'", "'\\''") + "'";
export async function runCommand(file: string, args: string[], timeout = 15000): Promise<Buffer> {
  try { const r = await exec(file, args, { encoding: 'buffer', timeout, maxBuffer: 24 * 1024 * 1024 }); return r.stdout; }
  catch (e: any) { throw new Error(`${path.basename(file)}: ${String(e.stderr || e.message).slice(0, 1500)}`); }
}
export async function adbPath() {
  for (const p of [process.env.MTEST_ADB_PATH, path.join(os.homedir(), 'Android/sdk/platform-tools/adb'), path.join(os.homedir(), 'Library/Android/sdk/platform-tools/adb')]) {
    if (p) try { await access(p); return p; } catch {}
  }
  return 'adb';
}
export async function devices(): Promise<Device[]> {
  const out: Device[] = [];
  try {
    const lines = (await runCommand(await adbPath(), ['devices', '-l'])).toString().split('\n').slice(1);
    for (const line of lines) {
      const m = /^(\S+)\s+(device|offline|unauthorized)\b(.*)$/.exec(line); if (!m) continue;
      out.push({ id: m[1]!, platform: 'android', status: m[2]!, name: /model:(\S+)/.exec(m[3]!)?.[1] ?? m[1]!, kind: m[1]!.startsWith('emulator-') ? 'simulator' : 'physical' });
    }
  } catch {}
  try {
    const all = JSON.parse((await runCommand('xcrun', ['simctl', 'list', 'devices', 'booted', '--json'])).toString());
    for (const list of Object.values(all.devices ?? {}) as any[][]) for (const d of list) out.push({ id: d.udid, name: d.name, platform: 'ios', kind: 'simulator', status: d.state.toLowerCase() });
  } catch {}
  if (process.env.MTEST_WDA_URL) out.push({ id: 'ios-wda', name: 'iOS WebDriverAgent', platform: 'ios', kind: 'physical', status: 'configured', wdaUrl: process.env.MTEST_WDA_URL });
  try {
    for (const line of (await runCommand(process.env.MTEST_HDC_PATH ?? 'hdc', ['list', 'targets'])).toString().trim().split('\n'))
      if (line && !line.startsWith('[')) out.push({ id: line, name: line, platform: 'harmony', status: 'connected', kind: 'physical' });
  } catch {}
  return out;
}
export function parseElements(xml: string): Element[] {
  const root = new XMLParser({ ignoreAttributes: false, attributeNamePrefix: '', processEntities: true }).parse(xml);
  const result: Element[] = [];
  const walk = (n: any) => {
    if (!n || typeof n !== 'object') return;
    if (Array.isArray(n)) { n.forEach(walk); return; }
    const m = /^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/.exec(String(n.bounds ?? ''));
    if (m && n.enabled !== 'false') {
      const bounds = m.slice(1).map(Number) as Element['bounds'];
      if (bounds[2] > bounds[0] && bounds[3] > bounds[1]) result.push({packageName:String(n.package??''),scrollable:n.scrollable==='true', id: String(result.length), text: String(n.text ?? ''), description: String(n['content-desc'] ?? ''), resourceId: String(n['resource-id'] ?? ''), className: String(n.class ?? ''), clickable: n.clickable === 'true', bounds });
    }
    for (const v of Object.values(n)) if (typeof v === 'object') walk(v);
  };
  walk(root); return result;
}

export interface Driver {
  device: Device;
  launch(appId: string, coldStart?:boolean): Promise<void>;
  observe(options?:{screenshot?:boolean;tree?:boolean}): Promise<Observation>;
  close?():Promise<void>;
  act(action: Action, observed: Observation): Promise<void>;
  startCapture(store: Store, runId: string): Promise<() => Promise<string[]>>;
}
export class ActionRejectedError extends Error { readonly dispatched=false; }
export class AndroidDriver implements Driver {
  private treeReader:AndroidTreeReader;
  async close(){await this.treeReader.close();}
  constructor(readonly device: Device) {this.treeReader=new AndroidTreeReader(this,device.id);}
  async adb(args: string[], timeout = 15000) { return runCommand(await adbPath(), ['-s', this.device.id, ...args], timeout); }
  async shell(args: string[], timeout = 15000) { return this.adb(['shell', args.map(quote).join(' ')], timeout); }
  async launch(appId: string, coldStart=false) {
    if (!/^[a-zA-Z0-9_.]+$/.test(appId)) throw new Error('Invalid app ID');
    const user = (await this.shell(['am', 'get-current-user'])).toString().trim();
    const resolved = (await this.shell(['cmd', 'package', 'resolve-activity', '--brief', '--user', user, '-a', 'android.intent.action.MAIN', '-c', 'android.intent.category.LAUNCHER', appId])).toString();
    const activity = resolved.split('\n').map(x => x.trim()).find(x => x.startsWith(appId + '/'));
    if (!activity) throw new Error('App launcher not found: ' + appId);
    if(coldStart)await this.shell(['am','force-stop','--user',user,appId]);
    const response = (await this.shell(['am', 'start', '-W', '--user', user, '-n', activity])).toString();
    if (/Error:|Exception/.test(response)) throw new Error(response);
  }
  async observe(options:{screenshot?:boolean;tree?:boolean}={}): Promise<Observation> {
    const started=performance.now(),timings:Record<string,number>={};
    const timed=async<T>(key:string,call:()=>Promise<T>)=>{const t=performance.now();try{return await call();}finally{timings[key]=Math.round(performance.now()-t);}};
    const [snapshot,shot]=await Promise.all([
      options.tree===false?Promise.resolve({value:undefined,error:'本观察仅采集截图，UI 树尚未采集'}):timed('treeMs',()=>this.treeReader.read()).then(value=>({value,error:undefined as string|undefined})).catch(e=>({value:undefined,error:String(e.message)})),
      options.screenshot===false?Promise.resolve(undefined):timed('screenshotMs',()=>this.adb(['exec-out','screencap','-p'])),
    ]);
    let png=shot;
    const window=snapshot.value?.deviceState?'':(await timed('windowMs',()=>this.shell(['dumpsys','window']))).toString();
    const sizes=[...window.matchAll(/\bcur=(\d+)x(\d+)/g)];
    // Multiple displays or unknown geometry need a real current screenshot, never guessed bounds.
    const helper=snapshot.value?.deviceState;
    const geometry=helper?[helper.width,helper.height]:sizes.length===1?[Number(sizes[0]![1]),Number(sizes[0]![2])]:undefined;
    if(!png&&!geometry)png=await timed('geometryScreenshotMs',()=>this.adb(['exec-out','screencap','-p']));
    if(png&&(png.length<24||png.toString('hex',0,8)!=='89504e470d0a1a0a'))throw new Error('Invalid device screenshot');
    const width=png?png.readUInt32BE(16):geometry![0]!,height=png?png.readUInt32BE(20):geometry![1]!;
    if(width<=0||height<=0)throw new Error('Invalid screen geometry');
    const focused=helper?.appId??/mCurrentFocus=Window\{[^\n]*?\s(?:u\d+\s+)?([\w.]+)\//.exec(window)?.[1]??/mFocusedApp=.*?\s([\w.]+)\//.exec(window)?.[1]??'';
    timings.totalMs=Math.round(performance.now()-started);
    const tree=snapshot.value;
    return{id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),appId:focused,width,height,screenshot:png?.toString('base64'),tree:tree?.raw??'',treeFormat:tree?.format,treeSource:tree?.source,deviceSnapshotId:helper?.snapshotId,deviceCapturedAtMs:helper?.capturedAtMs,elements:tree?.elements??(tree?parseElements(tree.raw):[]),treeError:snapshot.error,warnings:tree?.warnings,timings};
  }
  async act(input: Action, observed: Observation) {
    const action = ActionSchema.parse(input);
    if (action.type === 'observe') return;
    if (action.type === 'wait') { await new Promise(r => setTimeout(r, action.milliseconds)); return; }
    if (action.observationId !== observed.id || observed.deviceId !== this.device.id) throw new ActionRejectedError('Stale or foreign observation');
    if (Date.now() - Date.parse(observed.at) > 30000) throw new ActionRejectedError('Observation expired; observe again');
    if (action.type === 'tap') {
      const target = observed.elements.find(e => e.id === action.elementId); if (!target) throw new ActionRejectedError('Unknown element');
      const fresh = await this.observe({screenshot:false});
      if (!fresh.appId || fresh.appId !== observed.appId || fresh.width !== observed.width || fresh.height !== observed.height) throw new ActionRejectedError('Screen context changed or unknown; observe again');
      const matches = fresh.elements.filter(e => e.resourceId === target.resourceId && e.text === target.text && e.description === target.description && e.className === target.className);
      const exact = matches.filter(e => e.bounds.every((v, i) => Math.abs(v - target.bounds[i]!) < 5));
      const chosen = matches.length === 1 ? matches[0] : exact.length === 1 ? exact[0] : undefined;
      if (!chosen) throw new ActionRejectedError('Target changed or ambiguous; observe again');
      const [x1,y1,x2,y2] = chosen.bounds;
      await this.shell(['input', 'tap', String(Math.round((x1+x2)/2)), String(Math.round((y1+y2)/2))]);
    } else if (action.type === 'tap_point') {
      if(!observed.screenshot)throw new ActionRejectedError('Pixel target needs a fresh screenshot; request visual observation');
      const png = await this.adb(['exec-out', 'screencap', '-p']);
      if (bytesHash(png) !== bytesHash(Buffer.from(observed.screenshot, 'base64'))) throw new ActionRejectedError('Pixel target changed; select an element or observe again');
      await this.shell(['input', 'tap', String(Math.min(observed.width-1,Math.round(action.x*observed.width))), String(Math.min(observed.height-1,Math.round(action.y*observed.height)))]);
    } else if (action.type === 'swipe') {
      const xy = [action.fromX*observed.width,action.fromY*observed.height,action.toX*observed.width,action.toY*observed.height].map(n => String(Math.round(n)));
      await this.shell(['input', 'swipe', ...xy, String(action.durationMs)]);
    } else if (action.type === 'back') await this.shell(['input', 'keyevent', '4']);
    else if (action.type === 'type') {
      if (!/^[\x20-\x7e]*$/.test(action.text)) throw new ActionRejectedError('Unicode input requires an installed test IME; no text was sent');
      await this.shell(['input', 'text', action.text.replaceAll('%', '\\%').replaceAll(' ', '%s')]);
    }
  }
  async startCapture(store: Store, runId: string) {
    const remote = `/sdcard/mtest-${runId}.mp4`;
    const adb = await adbPath();
    const startedAt = Date.now();
    const script = `screenrecord --time-limit 180 --bit-rate 2000000 ${quote(remote)} & recording_pid=$!; echo MTEST_PID=$recording_pid; wait $recording_pid`;
    const video = spawn(adb, ['-s', this.device.id, 'shell', script], { stdio: ['ignore', 'pipe', 'pipe'] });
    let error = '', pidOutput = '', remotePid: string | undefined;
    video.stdout?.on('data', d => { pidOutput += d.toString(); remotePid = /MTEST_PID=(\d+)/.exec(pidOutput)?.[1]; });
    video.stderr?.on('data', d => { error = (error + d.toString()).slice(-2000); });
    video.on('error', e => { error = e.message; });
    const logs = spawn(adb, ['-s', this.device.id, 'logcat', '-v', 'threadtime', '-T', '1'], { stdio: ['ignore', 'pipe', 'ignore'] });
    logs.on('error', e => { error += `; logcat: ${e.message}`; });
    const parts: Buffer[] = []; let size = 0, logTruncated = false;
    logs.stdout?.on('data', d => { if (size < 2 * 1024 * 1024) { parts.push(d); size += d.length; } else logTruncated = true; });
    await store.event(runId, 'capture_started', { recordingLimitSeconds: 180, logsLimitBytes: 2 * 1024 * 1024 });
    return async () => {
      if (remotePid && video.exitCode === null) await this.shell(['kill', '-INT', remotePid]).catch(e => { error += e.message; });
      else if (video.exitCode === null) video.kill('SIGTERM');
      logs.kill('SIGTERM');
      if (video.exitCode === null) await Promise.race([new Promise<void>(r => video.once('exit', () => r())), new Promise<void>(r => setTimeout(r, 2500))]);
      const paths: string[] = [];
      const relative = `runs/${runId}/${id('recording')}.mp4`;
      const local = store.file(relative);
      try {
        await this.adb(['pull', remote, local], 45000);
        await chmod(local, 0o600);
        const info = await stat(local);
        if (info.size < 32) throw new Error('Recording file is empty');
        paths.push(relative);
        await store.event(runId, 'video_coverage', { path: relative, completeWindow: Date.now() - startedAt < 180000, bytes: info.size });
      } catch (e: any) {
        await store.event(runId, 'capture_warning', { message: error || e.message, evidenceMissing: 'video' });
      }
      paths.push(await store.blob(runId, id('logcat') + '.log', Buffer.concat(parts)));
      if (logTruncated) await store.event(runId, 'capture_warning', { message: 'Log capture reached its size limit', evidenceTruncated: 'logcat' });
      await this.shell(['rm', '-f', remote]).catch(() => {});
      return paths;
    };
  }
}

export class DeviceLock {
  private token = id('lock'); private filename = '';
  async acquire(store: Store, deviceId: string) {
    this.filename = store.file('locks', bytesHash(Buffer.from(deviceId)) + '.json');
    await mkdir(path.dirname(this.filename), { recursive: true, mode: 0o700 });
    try { const f = await open(this.filename,'wx',0o600); await f.writeFile(JSON.stringify({token:this.token,pid:process.pid,deviceId})); await f.close(); }
    catch (e: any) { if(e.code==='EEXIST') throw new Error('Device is owned by another run; release it before continuing'); throw e; }
  }
  async release() {
    if (!this.filename) return;
    const v = JSON.parse(await readFile(this.filename,'utf8'));
    if(v.token!==this.token) throw new Error('Device lease ownership changed'); await unlink(this.filename); this.filename='';
  }
}

export function driverFor(device: Device): Driver {
  if (device.platform === 'android') return new AndroidDriver(device);
  throw new Error(`${device.platform} execution is not yet implemented; this device cannot be marked verified`);
}
