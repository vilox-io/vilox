import { ActionRejectedError,TargetChangedError } from './errors.js';
import { AndroidForwardOwnershipError } from './android-forwards.js';
import { roleFor } from './roles.js';
import { randomUUID } from 'node:crypto';
import { createConnection } from 'node:net';
import { XMLBuilder, XMLParser, XMLValidator } from 'fast-xml-parser';
import type { Element } from './contracts.js';

interface Transport { adb(args: string[], timeout?: number): Promise<Buffer>; shell(args: string[], timeout?: number): Promise<Buffer>; }
export const SUPPORTED_COLLECTOR_REVISION=37;
export type AndroidScreenshotBackend='accessibility'|'adb';
export interface AndroidScreenshot { bytes:Buffer; capturedUptimeMs:number; context:{appId:string;windowId:number;width:number;height:number;rotation:number}; }
export interface TreeSnapshot { unlocked?: boolean; visibilityModel?: 'per-node'|'ancestor-clipped'; collectorTimings?: Record<string,number>; treeComplete?: boolean; treeScope?: string; raw: string; format: 'json'|'xml'; source: string; elements?: Element[]; warnings: string[]; deviceState?: { appId: string; width: number; height: number; rotation: number; snapshotId: string; capturedAtMs: number }; }

const bool = (value: unknown): boolean|undefined => value === true || value === 'true' || value === 1 ? true : value === false || value === 'false' || value === 0 ? false : undefined;
function bounds(value: unknown): Element['bounds']|undefined {
  const values = typeof value === 'string' ? value.match(/-?\d+/g)?.map(Number) : Array.isArray(value) ? value : value && typeof value === 'object' && 'right' in value ? [(value as any).left,(value as any).top,(value as any).right,(value as any).bottom] : undefined;
  return Array.isArray(values) && values.length === 4 && values.every(Number.isFinite) && values[2] >= values[0] && values[3] >= values[1] ? values as Element['bounds'] : undefined;
}
function password(node: any) {
  const attributes = node?.[':@'];
  return Boolean(node && typeof node === 'object' && (bool(node.password) || bool(node.isPassword) || bool(node['@_password']) || bool(attributes?.password) || bool(attributes?.isPassword) || bool(attributes?.['@_password']) || bool(attributes?.['@_isPassword'])));
}
const integer=(value:unknown):number|undefined=>Number.isInteger(value)?value as number:undefined;
const textLimit=(value:unknown):number|undefined=>Number.isSafeInteger(value)&&(value as number)>=0?value as number:undefined;
const windowTypes:Record<string,number>={application:1,input_method:2,system:3,accessibility_overlay:4,split_screen_divider:5};
type WindowContext=Pick<Element,'windowId'|'windowLayer'|'windowType'>;
export function normalizeTree(input: unknown,strict=false): Element[] {
  const elements: Element[] = [];
  const visit = (node: any, parentId?: string, inheritedPassword = false, inheritedWindow:WindowContext={}) => {
    if (Array.isArray(node)) return node.forEach(child => visit(child, parentId, inheritedPassword,inheritedWindow));
    if (!node || typeof node !== 'object') {if(strict)throw Error('Invalid native tree node');return;}
    const protectedValue = inheritedPassword || password(node), rect = bounds(node.bounds ?? node.boundsInScreen ?? node.rect);
    if(strict&&(!rect||elements.length>=12000||node.children!==undefined&&!Array.isArray(node.children)))throw Error('Native tree normalization is incomplete');
    const window:WindowContext={windowId:integer(node.windowId??node.window_id)??inheritedWindow.windowId,windowLayer:integer(node.windowLayer??node.window_layer)??inheritedWindow.windowLayer,windowType:integer(node.windowType)??(Object.hasOwn(windowTypes,node.window_type)?windowTypes[node.window_type]:undefined)??inheritedWindow.windowType};
    let id = parentId;
    if (rect) {
      const className = String(node.className ?? node.class ?? ''), editable = bool(node.editable ?? node.isEditable),heading=bool(node.is_heading??node.heading),role=heading===true?'heading':roleFor('android',className,editable);
      const text=(value:unknown)=>protectedValue?'':typeof value==='string'?value:undefined;
      id = String(elements.length);
      elements.push({ id, parentId, nativeId: node.nodeId, password: protectedValue, role, className, bounds: rect,rawBounds:bounds(node.rawBounds),...window,
        packageName: String(node.package ?? node.packageName ?? ''), resourceId: String(node.resourceId ?? node['resource-id'] ?? ''),
        text: protectedValue ? '' : String(node.text ?? node['@_text'] ?? ''), description: protectedValue ? '' : String(node.contentDescription ?? node['content-desc'] ?? node.description ?? node['@_content-desc'] ?? ''),
        textAvailable:!protectedValue&&(typeof node.text==='string'||typeof node['@_text']==='string'),
        placeholder:text(node.placeholder??(editable===true||role==='textbox'?node.hint:undefined)),hint:text(node.hint),stateDescription:text(node.state_description),errorText:text(node.error),paneTitle:text(node.pane_title),heading,drawingOrder:integer(node['drawing-order']??node.drawingOrder),
        enabled: bool(node.enabled ?? node.isEnabled), visible: bool(node.visible ?? node.isVisibleToUser ?? node['visible-to-user']),
        checkable: bool(node.checkable), selected: bool(node.selected), checked: bool(node.checked), focused: bool(node.focused ?? node.isFocused), editable,maxTextLength:textLimit(node.maxTextLength), scrollable: bool(node.scrollable ?? node.isScrollable), clickable: bool(node.clickable ?? node.isClickable) === true,
      });
    }
    if(node.children!==undefined)visit(node.children, id, protectedValue,window);
  };
  visit(input); return elements;
}
function redact(value: any, protectedValue = false): any {
  if (Array.isArray(value)) return value.map(item => redact(item, protectedValue));
  if (!value || typeof value !== 'object') return value;
  const hidden = protectedValue || password(value);
  return Object.fromEntries(Object.entries(value).map(([key,item]) => {
    if (key === ':@' && hidden && item && typeof item === 'object') return [key, Object.fromEntries(Object.entries(item).map(([attribute, content]) => [attribute,protectedTextField.test(attribute)?'':content]))];
    return [key, hidden && protectedTextField.test(key) ? '' : redact(item, hidden)];
  }));
}
const protectedTextField=/^(?:@_?)?(text|content-?desc|contentdescription|description|hint|placeholder|value|state[-_]?description|error(?:text)?|pane[-_]?title|tooltip)$/i;
export function redactAndroidTree(raw: string, format: 'json'|'xml') {
  if (format === 'json') { try { return JSON.stringify(redact(JSON.parse(raw))); } catch { throw Error('Invalid Android JSON tree'); } }
  const validation = XMLValidator.validate(raw); if (validation !== true) throw Error(`Invalid Android XML tree at ${validation.err.line}:${validation.err.col}`);
  const options = { ignoreAttributes: false, attributeNamePrefix: '@_', preserveOrder: true, processEntities: true };
  return new XMLBuilder(options).build(redact(new XMLParser(options).parse(raw)));
}
export class HelperTransportError extends Error { readonly code = 'HELPER_CONNECTION_CLOSED'; constructor(readonly receivedBytes: number) { super(`Vela Helper connection closed after ${receivedBytes} bytes`); } }
export class HelperReadError extends Error { constructor(readonly code: string, readonly phase: string, readonly timings: Record<string,number>) { super(`Vela Helper: ${code}; phase=${phase}`); } }
export function validateVelaSnapshot(value: any, requestId: string) {
  if(value?.protocol!==1||value?.collectorRevision!==SUPPORTED_COLLECTOR_REVISION||value?.requestId!==requestId)throw Error('Vela Helper snapshot identity mismatch');
  if (value.ok === false && typeof value.error === 'string') throw new HelperReadError(value.error, String(value.failurePhase ?? value.phase ?? 'unknown'), value.collectorTimings ?? {});
  if (value.ok !== true || value.degraded === true || !Array.isArray(value.hierarchy) || !value.appId || !value.snapshotId || !Number.isFinite(value.capturedAtMs) || !value.screen || !Number.isInteger(value.screen.width) || !Number.isInteger(value.screen.height)) throw Error('Vela Helper did not return a complete current snapshot');
  if (!Number.isInteger(value.activeWindowId) || !value.hierarchy.some((root: any) => root?.windowId === value.activeWindowId && root?.package === value.appId)) throw Error('Vela Helper tree does not cover the active App');
  if (value.treeComplete === true && (value.truncated === true || value.incomplete === true)) throw Error('Contradictory helper completeness');
  return value.treeScope === 'active-window-and-ime-with-occluders' ? { ...value, treeComplete: false } : value;
}
export function validateVelaScreenshot(value:any,requestId:string):AndroidScreenshot {
  if(value?.protocol!==1||value?.requestId!==requestId||value?.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error('Vela Helper screenshot identity mismatch');
  if(value.ok===false&&typeof value.error==='string')throw new HelperReadError(value.error,String(value.failurePhase??value.phase??'unknown'),{});
  const image=value.image,context=value.context;
  if(value.ok!==true||value.unlocked!==true||image?.mimeType!=='image/png'||typeof image.base64!=='string'||image.base64.length>7*1024*1024||!Number.isSafeInteger(image.capturedUptimeMs)||image.capturedUptimeMs<0||!context||typeof context.appId!=='string'||!context.appId||!Number.isInteger(context.windowId)||!Number.isInteger(context.rotation)||context.rotation<0||context.rotation>3)throw Error('Vela Helper screenshot metadata is invalid');
  const bytes=Buffer.from(image.base64,'base64');
  if(bytes.length<45||bytes.toString('hex',0,8)!=='89504e470d0a1a0a'||bytes.toString('ascii',12,16)!=='IHDR'||bytes.subarray(-12).toString('hex')!=='0000000049454e44ae426082'||bytes.toString('base64')!==image.base64)throw Error('Vela Helper screenshot is not a complete PNG');
  for(const [key,offset] of [['width',16],['height',20]] as const)if(!Number.isSafeInteger(context[key])||context[key]<=0||image[key]!==context[key]||bytes.readUInt32BE(offset)!==context[key])throw Error('Vela Helper screenshot geometry mismatch');
  return{bytes,capturedUptimeMs:image.capturedUptimeMs,context};
}
export class AndroidTreeReader {
  private transportFailure?: HelperTransportError;
  private actionsAvailable = false; private forward?: string; private forwardSocket?: string; private helperEnabled?: boolean;private backend?:AndroidScreenshotBackend;
  private nativePending=false;private helperInstance?:string;
  constructor(private transport: Transport, private serial: string) {}
  private async enabled() {
    if (this.helperEnabled !== undefined) return this.helperEnabled;
    const packages = (await this.transport.shell(['pm','list','packages'])).toString();
    if (!packages.includes('package:dev.vela.helper')) return this.helperEnabled = false;
    const services = (await this.transport.shell(['settings','get','secure','enabled_accessibility_services'])).toString();
    return this.helperEnabled = services.includes('dev.vela.helper/.TreeService') || services.includes('dev.vela.helper/dev.vela.helper.TreeService');
  }
  private async exchange(request: string) {
    if (!this.forward) { const port = (await this.transport.adb(['forward','tcp:0','localabstract:vela_a11y_v1'])).toString().trim(); if (!/^\d+$/.test(port)) throw Error('Invalid helper forward port'); this.forward = 'tcp:' + port; this.forwardSocket = 'vela_a11y_v1'; }
    const requestBytes=Buffer.from(request,'utf8');if(requestBytes.length<2||requestBytes.length>512*1024)throw Error('Helper request size is invalid');const header=Buffer.alloc(4);header.writeUInt32BE(requestBytes.length);
    const sent=JSON.parse(request),mutation=sent.command!=='health';if(mutation)this.nativePending=true;
    const text = await new Promise<string>((resolve,reject) => {
      const socket = createConnection({ host: '127.0.0.1', port: Number(this.forward!.slice(4)) });let chunks:Buffer[]=[],received=0,expected:number|undefined,done=false;
      const end = (error?: Error,value?:string) => { if (done) return; done = true; socket.destroy(); error ? reject(error) : resolve(value!); };
      socket.setTimeout(6500, () => end(Error('Helper response timeout')));socket.on('error', end);socket.on('connect',()=>socket.write(Buffer.concat([header,requestBytes])));
      socket.on('data',(chunk:Buffer)=>{chunks.push(Buffer.from(chunk));received+=chunk.length;if(received>8*1024*1024+4){end(Error('Helper tree too large'));return;}if(expected===undefined&&received>=4){const data=Buffer.concat(chunks,received);expected=data.readUInt32BE(0);if(expected<2||expected>8*1024*1024){end(Error('Helper response size is invalid'));return;}chunks=[data];}if(expected!==undefined&&received>=expected+4){if(received!==expected+4){end(Error('Helper response framing is invalid'));return;}const data=Buffer.concat(chunks,received);end(undefined,data.toString('utf8',4));}});
      socket.on('end', () => end(new HelperTransportError(received)));
    }).catch(error => { if (error instanceof HelperTransportError) this.transportFailure = error; throw error; });
    const value=JSON.parse(text);
    if(this.helperInstance&&value.instance!==this.helperInstance)throw Error('Helper instance changed before operation completion was confirmed');
    if(value.busy===false&&value.protocol===1&&value.requestId===sent.requestId&&value.collectorRevision===SUPPORTED_COLLECTOR_REVISION&&value.instance===this.helperInstance)this.nativePending=false;return value;
  }
  async health() { const requestId = randomUUID(), value = await this.exchange(JSON.stringify({ protocol: 1, requestId, command: 'health' })); if (value.protocol !== 1 || value.requestId !== requestId || value.ok !== true || value.connected !== true||typeof value.busy!=='boolean'||!Number.isSafeInteger(value.collectorRevision)||typeof value.instance!=='string'||!value.instance) throw Error('Vela Helper health unavailable');this.helperInstance??=value.instance;return { collectorRevision: Number(value.collectorRevision), screenshotBackend:value.screenshotBackend as unknown, instance: String(value.instance), busy: value.busy as boolean, phase: String(value.phase), operationAgeMs: Number(value.operationAgeMs), lastFailurePhase: String(value.lastFailurePhase ?? ''), lastOperationDurationMs: Number(value.lastOperationDurationMs ?? 0), collectorTimings: value.collectorTimings ?? {} }; }
  async screenshotBackend():Promise<AndroidScreenshotBackend>{
    if(this.transportFailure)throw this.transportFailure;
    if(!await this.enabled())throw Error('Vela Helper unavailable: install and enable accessibility');
    if(!this.backend){const health=await this.health();if(health.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error(`Vela Helper collector revision ${health.collectorRevision} does not match host revision ${SUPPORTED_COLLECTOR_REVISION}`);if(health.screenshotBackend!=='accessibility'&&health.screenshotBackend!=='adb')throw Error('Vela Helper screenshot capability unavailable');this.backend=health.screenshotBackend;}
    return this.backend;
  }
  async screenshot():Promise<AndroidScreenshot>{
    this.actionsAvailable=false;
    if(await this.screenshotBackend()!=='accessibility')throw Error('Native accessibility screenshots require Android 11 or later');
    const requestId=randomUUID();return validateVelaScreenshot(await this.exchange(JSON.stringify({protocol:1,requestId,command:'screenshot'})),requestId);
  }
  async action(payload: Record<string,unknown>) {
    if (!this.actionsAvailable) return false;
    const requestId = randomUUID(), value = await this.exchange(JSON.stringify({ protocol: 1, requestId, command: 'action', ...payload }));
    if (value.requestId !== requestId || value.protocol !== 1 || value.collectorRevision!==SUPPORTED_COLLECTOR_REVISION) throw Error('Helper action outcome unavailable');
    if (value.actionStatus === 'rejected' && value.dispatched === false){
      if(value.error==='TARGET_CHANGED')throw new TargetChangedError('Vela Helper TARGET_CHANGED before dispatch');
      const nativeCode=typeof value.error==='string'&&/^[A-Z0-9_]{1,80}$/.test(value.error)?value.error:'UNSPECIFIED';
      const maxTextLength=textLimit(value.maxTextLength);
      throw Object.assign(new ActionRejectedError('Vela Helper rejected input before dispatch: '+nativeCode+(maxTextLength===undefined?'':` (native field capacity ${maxTextLength} UTF-16 code units)`)),{diagnostic:{nativeCode,...(maxTextLength===undefined?{}:{maxTextLength})}});
    }
    if (value.ok !== true || value.actionStatus !== 'completed' || value.dispatched!==true) throw Error('Helper action outcome unknown');
    return true;
  }
  async clipboard(operation:'clipboard.read'|'clipboard.write',text?:string){
    await this.screenshotBackend();this.actionsAvailable=false;const requestId=randomUUID(),value=await this.exchange(JSON.stringify({protocol:1,requestId,command:'clipboard',operation,foreground:true,...(text===undefined?{}:{text})}));
    if(value.protocol!==1||value.requestId!==requestId||value.collectorRevision!==SUPPORTED_COLLECTOR_REVISION||value.ok!==true||!value.result)throw new Error('Clipboard native outcome is unavailable');
    if(operation==='clipboard.read'&&(typeof value.result.text!=='string'||value.result.text.length>65536)||operation==='clipboard.write'&&value.result.verified!==true)throw new Error('Clipboard receipt is invalid');
    return value.result as {text?:string;verified?:true};
  }
  async permissions(appId:string,permission:string){
    await this.screenshotBackend();const requestId=randomUUID(),value=await this.exchange(JSON.stringify({protocol:1,requestId,command:'permissions',appId,permission})),state=value.result;
    if(value.protocol!==1||value.requestId!==requestId||value.collectorRevision!==SUPPORTED_COLLECTOR_REVISION||value.ok!==true||state?.appId!==appId||state.permission!==permission||state.declared!==true||typeof state.granted!=='boolean'||typeof state.runtime!=='boolean'||!Number.isSafeInteger(state.uid)||state.uid<0||state.source!=='android-package-manager')throw new ActionRejectedError('Native App permission state is unavailable');
    return state as {appId:string;permission:string;uid:number;granted:boolean;declared:true;runtime:boolean;source:string};
  }
  async quiesce(){
    const end=Date.now()+5000;
    while(this.nativePending){const health=await this.health();if(health.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error('Helper instance changed before native cleanup was confirmed');if(health.busy){if(Date.now()>=end)throw Error('Helper native operation cleanup is unconfirmed');await new Promise(resolve=>setTimeout(resolve,50));}else this.nativePending=false;}
  }
  async read(options: { includeInvisible?: boolean; clearCache?: boolean } = {}): Promise<TreeSnapshot> {
    this.actionsAvailable = false; if (this.transportFailure) throw this.transportFailure; if (!await this.enabled()) throw Error('Vela Helper unavailable: install and enable accessibility');
    try {
      await this.screenshotBackend();
      const requestId = randomUUID(), value = validateVelaSnapshot(await this.exchange(JSON.stringify({ protocol: 1, requestId, command: 'snapshot', includeInvisible: options.includeInvisible === true, scope: options.includeInvisible ? 'all' : 'active', ...(options.clearCache ? { clearCache: true } : {}) })), requestId);
      this.actionsAvailable = value.actionsAvailable === true;
      return { unlocked: value.unlocked === true, visibilityModel: value.visibilityModel, collectorTimings: value.collectorTimings, treeComplete: value.treeComplete === true, treeScope: value.treeScope ?? 'unknown', raw: redactAndroidTree(JSON.stringify(value), 'json'), format: 'json', source: value.collector === 'artemis' ? 'artemis-helper' : 'vela-helper', elements: normalizeTree(value.hierarchy,true), deviceState: { appId: value.appId, width: value.screen.width, height: value.screen.height, rotation: value.screen.rotation, snapshotId: value.snapshotId, capturedAtMs: value.capturedAtMs }, warnings: [] };
    } catch (error) { if (error instanceof AndroidForwardOwnershipError) throw error; throw error; }
  }
  async close() {
    if(!this.forward)return;
    await this.quiesce();
    const forward=this.forward;await this.transport.adb(['forward','--remove',forward]);this.forward=undefined;this.forwardSocket=undefined;
  }
}
