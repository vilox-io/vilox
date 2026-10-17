import { ActionRejectedError,TargetChangedError,NativeCommandRejectedError } from './errors.js';
import { AndroidForwardOwnershipError } from './android-forwards.js';
import { roleFor } from './roles.js';
import { randomUUID } from 'node:crypto';
import { createConnection } from 'node:net';
import { XMLBuilder, XMLParser, XMLValidator } from 'fast-xml-parser';
import type { Element } from './contracts.js';
import {AndroidChannelReconcileInputSchema,AndroidChannelRecoveryError,type AndroidChannelState,type AndroidChannelReceipt,type AndroidChannelReconcileInput} from './android-channel.js';
import type {DeviceOwnership} from './native-process.js';
import {hostname} from 'node:os';
import {RunControlStateSchema,type RunControlState,type RunTask} from './run-control.js';

interface Transport { adb(args: string[], timeout?: number): Promise<Buffer>; shell(args: string[], timeout?: number): Promise<Buffer>; allocateHelperChannel?(excludedLocal:string):Promise<Buffer>; }
export const SUPPORTED_COLLECTOR_REVISION=39;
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
function parseUiAutomatorXml(raw:string):Element[]{
  const root=new XMLParser({ignoreAttributes:false,attributeNamePrefix:'',processEntities:true}).parse(raw);
  const adapt=(value:any):any=>Array.isArray(value)?value.map(adapt):value&&typeof value==='object'?{...value,children:Object.values(value).filter(item=>item&&typeof item==='object').flatMap(item=>{const child=adapt(item);return Array.isArray(child)?child:[child];})}:value;
  return normalizeTree(adapt(root),false);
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
export class HelperTransportError extends Error { readonly code = 'HELPER_CONNECTION_CLOSED'; constructor(readonly receivedBytes: number) { super(`Vilox Helper connection closed after ${receivedBytes} bytes`); } }
class HelperIdentityError extends Error {}
export class HelperRequestNotSentError extends ActionRejectedError {
  override readonly code='HELPER_REQUEST_NOT_SENT';
  readonly diagnostic;
  constructor(requestId:string,command:string,cause:unknown,context?:{deviceId:string;generation:number;helperInstance?:string}){
    super('Vilox Helper connection failed before request write; no request dispatched',{cause});
    this.diagnostic={...context,requestId,command,stage:'connect' as const,dispatched:false};
  }
}
export class HelperReadError extends Error { constructor(readonly code: string, readonly phase: string, readonly timings: Record<string,number>,details:string[]=[]) { super(`Vilox Helper: ${code}; phase=${phase}${details.length?'; '+details.join('; '):''}`); } }
function completenessWarnings(value:any):string[]{
  if(value.incomplete!==true&&value.truncated!==true)return [];
  const reasons=Array.isArray(value.incompleteReasons)?value.incompleteReasons:[];
  const details=reasons.filter((reason:any)=>reason&&/^[A-Z_]{1,80}$/.test(reason.code)&&/^(?:windows|w-?\d+(?:\/\d+)*)$/.test(reason.path)&&Number.isSafeInteger(reason.count)&&reason.count>0)
    .map((reason:any)=>`${reason.code} at ${reason.path}${Number.isSafeInteger(reason.childIndex)&&reason.childIndex>=0?` child ${reason.childIndex}`:''} (${reason.count})`);
  return [`Android UI tree incomplete: ${value.truncated===true?'native collection limit reached':details.join('; ')||'native subtree unavailable'}`];
}
export function validateViloxSnapshot(value: any, requestId: string) {
  if(value?.protocol!==1||value?.collectorRevision!==SUPPORTED_COLLECTOR_REVISION||value?.requestId!==requestId)throw Error('Vilox Helper snapshot identity mismatch');
  if (value.ok === false && typeof value.error === 'string') throw new HelperReadError(value.error, String(value.failurePhase ?? value.phase ?? 'unknown'), value.collectorTimings ?? {},completenessWarnings(Array.isArray(value.collectionAttempts)?value.collectionAttempts.at(-1)??value:value));
  if (value.ok !== true || value.degraded === true || !Array.isArray(value.hierarchy) || !value.appId || !value.snapshotId || !Number.isFinite(value.capturedAtMs) || !value.screen || !Number.isInteger(value.screen.width) || !Number.isInteger(value.screen.height)) throw Error('Vilox Helper did not return a complete current snapshot');
  if (!Number.isInteger(value.activeWindowId) || !value.hierarchy.some((root: any) => root?.windowId === value.activeWindowId && root?.package === value.appId)) throw Error('Vilox Helper tree does not cover the active App');
  if (value.treeComplete === true && (value.truncated === true || value.incomplete === true)) throw Error('Contradictory helper completeness');
  return value.treeScope === 'active-window-and-ime-with-occluders' ? { ...value, treeComplete: false } : value;
}
export function validateViloxScreenshot(value:any,requestId:string):AndroidScreenshot {
  if(value?.protocol!==1||value?.requestId!==requestId||value?.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error('Vilox Helper screenshot identity mismatch');
  if(value.ok===false&&typeof value.error==='string')throw new HelperReadError(value.error,String(value.failurePhase??value.phase??'unknown'),{});
  const image=value.image,context=value.context;
  if(value.ok!==true||value.unlocked!==true||image?.mimeType!=='image/png'||typeof image.base64!=='string'||image.base64.length>7*1024*1024||!Number.isSafeInteger(image.capturedUptimeMs)||image.capturedUptimeMs<0||!context||typeof context.appId!=='string'||!context.appId||!Number.isInteger(context.windowId)||!Number.isInteger(context.rotation)||context.rotation<0||context.rotation>3)throw Error('Vilox Helper screenshot metadata is invalid');
  const bytes=Buffer.from(image.base64,'base64');
  if(bytes.length<45||bytes.toString('hex',0,8)!=='89504e470d0a1a0a'||bytes.toString('ascii',12,16)!=='IHDR'||bytes.subarray(-12).toString('hex')!=='0000000049454e44ae426082'||bytes.toString('base64')!==image.base64)throw Error('Vilox Helper screenshot is not a complete PNG');
  for(const [key,offset] of [['width',16],['height',20]] as const)if(!Number.isSafeInteger(context[key])||context[key]<=0||image[key]!==context[key]||bytes.readUInt32BE(offset)!==context[key])throw Error('Vilox Helper screenshot geometry mismatch');
  return{bytes,capturedUptimeMs:image.capturedUptimeMs,context};
}
export class AndroidTreeReader {
  readonly controlAbort=new AbortController();
  private controlForward?:string;
  private runState?:RunControlState;
  private heartbeat?:ReturnType<typeof setTimeout>;
  private heartbeatWork?:Promise<void>;
  private controlClosing=false;
  private controlRepairing=false;
  private task?:RunTask;
  private transportFailure?: Error;
  private actionsAvailable = false; private forward?: string; private forwardSocket?: string; private helperEnabled?: boolean;private backend?:AndroidScreenshotBackend;
  private helperInstance?:string;
  private inFlight=false;
  private readonly channel:AndroidChannelState;
  constructor(private transport: Transport, private serial: string,private ownership?:DeviceOwnership,previous?:AndroidChannelState) {
    this.channel={version:1,deviceId:serial,sessionId:ownership?.sessionId,ownerPid:process.pid,generation:previous?.generation??0,phase:'idle',unknownRequests:previous?.unknownRequests??[],reconciliations:previous?.reconciliations??[]};
  }
  connectionState():AndroidChannelState{return structuredClone(this.channel);}
  runStatus(){return this.runState&&structuredClone(this.runState);}
  private binding(){const r=this.runState;return r?{nativeBootId:r.nativeBootId,sessionId:r.sessionId,leaseEpoch:r.leaseEpoch}:{};}
  assertRun(){if(this.runState)this.controlAbort.signal.throwIfAborted();}
  async externalInput<T>(work:()=>Promise<T>){
    this.assertRun();if(!this.runState)return work();
    const externalId=randomUUID();await this.runCall('external.begin',{externalId});
    // A definitive OS rejection settles this admitted command without input.
    // Lost or failed transports retain admission and are never replayed.
    let result:T;try{result=await work();}catch(error){if(error instanceof NativeCommandRejectedError)await this.runCall('external.end',{externalId});throw error;}
    await this.runCall('external.end',{externalId});return result;
  }
  private async runCall(operation:string,extra:Record<string,unknown>={}){
    if(!this.controlForward)throw new ActionRejectedError('Run control channel unavailable');
    const requestId=randomUUID(),value=JSON.parse(await this.exchangeAt(this.controlForward,JSON.stringify({protocol:1,command:'control',requestId,operation,...this.binding(),...extra}),async()=>{}));this.validateIdentity(value,requestId);
    if(value.ok!==true)throw new ActionRejectedError('Run: '+String(value.error??'CONTROL_FAILED'));
    const state=RunControlStateSchema.parse(value.run);if(this.runState&&(state.nativeBootId!==this.runState.nativeBootId||operation!=='release'&&(state.sessionId!==this.runState.sessionId||state.leaseEpoch!==this.runState.leaseEpoch)))throw new ActionRejectedError('Run native session changed');
    this.runState=state;await this.ownership?.store.put('run-status',this.ownership.sessionId,{...state,deviceId:this.serial,observedAt:new Date().toISOString()});return state;
  }
  private scheduleHeartbeat(){
    if(this.controlClosing||this.controlRepairing||this.controlAbort.signal.aborted)return;
    this.heartbeat=setTimeout(()=>{this.heartbeatWork=(async()=>{try{const state=await this.runCall('renew');if(state.state!=='connected')throw new ActionRejectedError('Phone stopped this task');}catch(error){this.controlAbort.abort(error);}finally{this.scheduleHeartbeat();}})();},2000);this.heartbeat.unref?.();
  }
  private async bindRun(health:any){
    if(health.controlProtocol!==1||!this.ownership?.sessionId||this.runState)return;
    const port=(await this.transport.adb(['forward','tcp:0','localabstract:vilox_control_v1'])).toString().trim();if(!/^[1-9]\d{0,4}$/.test(port)||Number(port)>65535)throw new ActionRejectedError('Run control port unavailable');this.controlForward='tcp:'+port;
    const state=await this.runCall('bind',{sessionId:this.ownership.sessionId,peer:hostname()});if(state.state!=='connected')throw new ActionRejectedError('Phone Run is not admitting this session');this.scheduleHeartbeat();
    if(this.task)await this.runCall('task',{title:this.task.title,appId:this.task.appId,phase:this.task.phase});
  }
  async runTask(task:RunTask){this.task=task;await this.screenshotBackend();this.assertRun();if(this.runState)await this.runCall('task',{title:task.title,appId:task.appId,phase:task.phase});}
  async runHistory(){return this.runCall('history');}
  private async restoreControlChannel(){
    if(!this.runState?.sessionId)return;
    this.controlRepairing=true;clearTimeout(this.heartbeat);await this.heartbeatWork;const previous=this.controlForward;let candidate:string|undefined;
    try{const port=(await this.transport.adb(['forward','tcp:0','localabstract:vilox_control_v1'])).toString().trim();if(!/^[1-9]\d{0,4}$/.test(port)||Number(port)>65535)throw Error('Invalid recovery control port');candidate='tcp:'+port;const requestId=randomUUID(),response=JSON.parse(await this.exchangeAt(candidate,JSON.stringify({protocol:1,requestId,command:'control',operation:'status'}),async()=>{}));this.validateIdentity(response,requestId);const state=RunControlStateSchema.parse(response.run);if(response.ok!==true||state.nativeBootId!==this.runState.nativeBootId||state.sessionId!==this.runState.sessionId||state.leaseEpoch!==this.runState.leaseEpoch)throw Error('Original Run session is unproved');this.controlForward=candidate;this.runState=state;candidate=undefined;if(previous)await this.transport.adb(['forward','--remove',previous]);}
    finally{if(candidate)await this.transport.adb(['forward','--remove',candidate]);this.controlRepairing=false;this.scheduleHeartbeat();}
  }
  private save(){return this.ownership?.recordAndroidChannel?.(this.connectionState())??Promise.resolve();}
  private recoveryError(message:string,stage:string,requestId?:string,cause?:unknown){return new AndroidChannelRecoveryError(message,{deviceId:this.serial,generation:this.channel.generation,helperInstance:this.helperInstance,requestId,stage},cause?{cause}:undefined);}
  private async enabled() {
    if (this.helperEnabled !== undefined) return this.helperEnabled;
    const packages = (await this.transport.shell(['pm','list','packages'])).toString();
    if (!packages.includes('package:dev.vilox.helper')) return this.helperEnabled = false;
    const services = (await this.transport.shell(['settings','get','secure','enabled_accessibility_services'])).toString();
    return this.helperEnabled = services.includes('dev.vilox.helper/.TreeService') || services.includes('dev.vilox.helper/dev.vilox.helper.TreeService');
  }
  private async exchangeAt(local:string,request:string,beforeWrite:()=>Promise<void>) {
    const requestBytes=Buffer.from(request,'utf8');if(requestBytes.length<2||requestBytes.length>512*1024)throw Error('Helper request size is invalid');const header=Buffer.alloc(4);header.writeUInt32BE(requestBytes.length);
    return new Promise<string>((resolve,reject) => {
      const socket = createConnection({ host: '127.0.0.1', port: Number(local.slice(4)) });let chunks:Buffer[]=[],received=0,expected:number|undefined,done=false;
      const end = (error?: Error,value?:string) => { if (done) return; done = true; socket.destroy(); error ? reject(error) : resolve(value!); };
      socket.setTimeout(6500, () => end(Error('Helper response timeout')));socket.on('error', end);socket.on('connect',()=>{void (async()=>{await beforeWrite();if(!done)socket.write(Buffer.concat([header,requestBytes]));})().catch(end);});
      socket.on('data',(chunk:Buffer)=>{chunks.push(Buffer.from(chunk));received+=chunk.length;if(received>8*1024*1024+4){end(Error('Helper tree too large'));return;}if(expected===undefined&&received>=4){const data=Buffer.concat(chunks,received);expected=data.readUInt32BE(0);if(expected<2||expected>8*1024*1024){end(Error('Helper response size is invalid'));return;}chunks=[data];}if(expected!==undefined&&received>=expected+4){if(received!==expected+4){end(Error('Helper response framing is invalid'));return;}const data=Buffer.concat(chunks,received);end(undefined,data.toString('utf8',4));}});
      socket.on('end', () => end(new HelperTransportError(received)));
    });
  }
  private validateIdentity(value:any,requestId:string){
    if(value?.protocol!==1||value?.requestId!==requestId||typeof value.instance!=='string'||!value.instance||!Number.isSafeInteger(value.collectorRevision)||value.collectorRevision<1||typeof value.busy!=='boolean')throw Error('Helper response identity is invalid');
    if(this.helperInstance&&value.instance!==this.helperInstance)throw new HelperIdentityError('Helper instance changed before operation completion was confirmed');
    if(this.channel.helper&&value.collectorRevision!==this.channel.helper.collectorRevision)throw new HelperIdentityError('Helper collector revision changed before operation completion was confirmed');
  }
  private settlementProved(value:any,requestId:string){return value.recoveryProtocol===1&&value.settlement?.requestId===requestId&&['settled','fenced'].includes(value.settlement?.status);}
  private async exchange(request:string){
    const sent=JSON.parse(request),nativeOperation=sent.command!=='health';
    if(this.inFlight)throw this.recoveryError('Helper already has an in-flight exchange','admission',sent.requestId);
    if(nativeOperation&&this.channel.pending)throw this.recoveryError('Helper native completion requires same-instance quiescence before another request','admission',sent.requestId);
    this.inFlight=true;let writeAttempted=false;
    try{
      if(!this.forward){
        this.channel.phase='allocating';await this.save();
        const port=(await this.transport.adb(['forward','tcp:0','localabstract:vilox_a11y_v1'])).toString().trim();
        if(!/^[1-9][0-9]{0,4}$/.test(port)||Number(port)>65535)throw Error('Invalid helper forward port');
        this.forward='tcp:'+port;this.forwardSocket='vilox_a11y_v1';this.channel.local=this.forward;this.channel.generation++;this.channel.phase='ready';await this.save();
      }
      const generation=this.channel.generation;
      if(nativeOperation){this.channel.lastRequest={requestId:sent.requestId,command:sent.command,generation,stage:'connect',dispatched:'no'};await this.save();}
      const text=await this.exchangeAt(this.forward,JSON.stringify({...sent,...this.binding()}),async()=>{
        // Persist conservative intent before any byte can reach native code.
        if(nativeOperation){this.channel.pending={requestId:sent.requestId,command:sent.command,generation,stage:'write_intent',dispatched:'possible'};await this.save();}
        writeAttempted=true;
      });
      const value=JSON.parse(text);this.validateIdentity(value,sent.requestId);
      if(nativeOperation)this.channel.lastRequest={requestId:sent.requestId,command:sent.command,generation,stage:'response',dispatched:'possible'};
      if(value.busy===false&&value.collectorRevision===SUPPORTED_COLLECTOR_REVISION&&value.instance===this.helperInstance&&(nativeOperation||value.ok===true&&value.connected===true&&(!this.channel.pending||this.settlementProved(value,this.channel.pending.requestId)))){
        this.channel.pending=undefined;this.channel.phase='ready';
      }
      await this.save();return value;
    }catch(error){
      this.actionsAvailable=false;
      if(nativeOperation){
        this.channel.lastRequest={requestId:sent.requestId,command:sent.command,generation:this.channel.generation,stage:writeAttempted?'unconfirmed':'connect',dispatched:writeAttempted?'possible':'no'};
        if(writeAttempted){this.channel.pending={...this.channel.lastRequest};this.channel.phase='unconfirmed';this.channel.unknownRequests.push({...this.channel.lastRequest});}
        else if(this.channel.pending?.requestId===sent.requestId)this.channel.pending=undefined;
      }
      if(writeAttempted){
        const failure=error instanceof HelperTransportError?error:Object.assign(new Error(error instanceof HelperIdentityError?error.message:'Vilox Helper response is unconfirmed',{cause:error}),{code:'HELPER_RESPONSE_UNCONFIRMED'});
        Object.assign(failure,{diagnostic:{deviceId:this.serial,requestId:sent.requestId,command:sent.command,generation:this.channel.generation,helperInstance:this.helperInstance,stage:'write_attempted',dispatched:nativeOperation?'possible':'no'}});
        this.transportFailure=failure;await this.save();throw failure;
      }
      await this.save();if(error instanceof AndroidForwardOwnershipError)throw error;
      throw new HelperRequestNotSentError(sent.requestId,sent.command,error,{deviceId:this.serial,generation:this.channel.generation,helperInstance:this.helperInstance});
    }finally{this.inFlight=false;}
  }
  async health() { const requestId = randomUUID(), value = await this.exchange(JSON.stringify({ protocol: 1, requestId, command: 'health',...(this.channel.pending?{settleRequestId:this.channel.pending.requestId}:{}) })); if (value.ok !== true || value.connected !== true) throw Error('Vilox Helper health unavailable');this.helperInstance??=value.instance;this.channel.helper={instance:this.helperInstance!,collectorRevision:value.collectorRevision};await this.save();await this.bindRun(value);return { controlProtocol:value.controlProtocol,run:value.run,collectorRevision: Number(value.collectorRevision), screenshotBackend:value.screenshotBackend as unknown, instance: String(value.instance), busy: value.busy as boolean, recoveryProtocol:value.recoveryProtocol as unknown, settlement:value.settlement as unknown, phase: String(value.phase), operationAgeMs: Number(value.operationAgeMs), lastFailurePhase: String(value.lastFailurePhase ?? ''), lastOperationDurationMs: Number(value.lastOperationDurationMs ?? 0), collectorTimings: value.collectorTimings ?? {} }; }
  /** Explicit, one-shot, health-only repair of this live reader. Never replay a request. */
  async reconcileConnection(input:AndroidChannelReconcileInput):Promise<AndroidChannelReceipt>{
    const value=AndroidChannelReconcileInputSchema.parse(input),prior=this.channel.reconciliations.find(item=>item.requestId===value.requestId);
    if(prior){
      if(prior.expectedGeneration!==value.expectedGeneration||prior.expectedHelperInstance!==value.expectedHelperInstance)throw this.recoveryError('Recovery request ID was already used with a different binding','admission',value.requestId);
      if(prior.status==='proved')return structuredClone(prior);
      throw this.recoveryError('Recovery request already attempted; inspect its durable receipt before a new explicit attempt','already_attempted',value.requestId);
    }
    if(this.inFlight||!this.forward||this.channel.phase==='closed'||this.channel.generation!==value.expectedGeneration||this.helperInstance!==value.expectedHelperInstance||this.channel.helper?.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw this.recoveryError('Recovery requires the current live channel generation and exact supported Helper identity','admission',value.requestId);
    const receipt:AndroidChannelReceipt={...value,status:'started',from:this.forward,generation:this.channel.generation,startedAt:new Date().toISOString(),nativeQuiescent:false,inputReplayed:false,businessOutcome:'unchanged',retiredPrevious:false,candidateCleanupPending:false};
    this.inFlight=true;this.actionsAvailable=false;this.channel.phase='reconciling';this.channel.reconciliations.push(receipt);
    const previous={generation:this.channel.generation,local:this.channel.local,pending:this.channel.pending?structuredClone(this.channel.pending):undefined};
    let candidate:string|undefined,adopted=false,stage='intent';
    try{
      await this.save();
      stage='allocation';
      const port=(await (this.transport.allocateHelperChannel?this.transport.allocateHelperChannel(receipt.from):this.transport.adb(['forward','tcp:0','localabstract:vilox_a11y_v1']))).toString().trim();
      if(!/^[1-9][0-9]{0,4}$/.test(port)||Number(port)>65535)throw Error('Invalid replacement helper port');
      candidate='tcp:'+port;receipt.to=candidate;receipt.candidateCleanupPending=true;await this.save();
      if(candidate===receipt.from)throw Error('Replacement helper channel must use a different port');
      const requestId=randomUUID();receipt.healthRequestId=requestId;await this.save();stage='health';
      const health=JSON.parse(await this.exchangeAt(candidate,JSON.stringify({protocol:1,requestId,command:'health',...(previous.pending?{settleRequestId:previous.pending.requestId}:{})}),async()=>{}));
      this.validateIdentity(health,requestId);
      if(health.ok!==true||health.connected!==true||health.busy!==false||health.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error('Replacement Helper health does not prove same-instance quiescence');
      if(previous.pending){
        if(!this.settlementProved(health,previous.pending.requestId))throw Object.assign(Error('The original request lacks a supported native settlement or fence'),{code:'REQUEST_SETTLEMENT_UNCONFIRMED'});
        receipt.settlement={protocol:1,requestId:previous.pending.requestId,status:health.settlement.status};
      }
      this.channel.generation++;this.channel.local=candidate;this.channel.pending=undefined;this.channel.phase='ready';
      receipt.generation=this.channel.generation;receipt.nativeQuiescent=true;stage='adoption_persistence';await this.save();
      this.forward=candidate;this.transportFailure=undefined;adopted=true;receipt.candidateCleanupPending=false;
      stage='control';await this.restoreControlChannel();
      stage='retirement';await this.transport.adb(['forward','--remove',receipt.from]);receipt.retiredPrevious=true;
      receipt.status='proved';receipt.finishedAt=new Date().toISOString();stage='receipt_persistence';await this.save();return structuredClone(receipt);
    }catch(error){
      if(!adopted){this.channel.generation=previous.generation;this.channel.local=previous.local;this.channel.pending=previous.pending;}
      if(candidate&&candidate!==receipt.from&&!adopted)try{await this.transport.adb(['forward','--remove',candidate]);receipt.candidateCleanupPending=false;}catch{receipt.candidateCleanupPending=true;}
      receipt.status='failed';receipt.code=stage==='retirement'?'PREVIOUS_CHANNEL_CLEANUP_UNCONFIRMED':['intent','adoption_persistence','receipt_persistence'].includes(stage)?'RECONCILIATION_PERSISTENCE_UNCONFIRMED':(error as any)?.code==='REQUEST_SETTLEMENT_UNCONFIRMED'?'REQUEST_SETTLEMENT_UNCONFIRMED':'CHANNEL_PROOF_UNCONFIRMED';receipt.finishedAt=new Date().toISOString();
      this.channel.phase=adopted?'ready':'unconfirmed';await this.save();
      throw this.recoveryError('Android channel reconciliation remains incomplete; inspect its receipt',stage,value.requestId,error);
    }finally{this.inFlight=false;}
  }
  async screenshotBackend():Promise<AndroidScreenshotBackend>{
    if(this.transportFailure)throw this.transportFailure;
    if(!await this.enabled())throw Error('Vilox Helper unavailable: install and enable accessibility');
    if(!this.backend){const health=await this.health();if(health.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error(`Vilox Helper collector revision ${health.collectorRevision} does not match host revision ${SUPPORTED_COLLECTOR_REVISION}`);if(health.screenshotBackend!=='accessibility'&&health.screenshotBackend!=='adb')throw Error('Vilox Helper screenshot capability unavailable');this.backend=health.screenshotBackend;}
    return this.backend;
  }
  async screenshot():Promise<AndroidScreenshot>{
    this.actionsAvailable=false;
    if(await this.screenshotBackend()!=='accessibility')throw Error('Native accessibility screenshots require Android 11 or later');
    const requestId=randomUUID();return validateViloxScreenshot(await this.exchange(JSON.stringify({protocol:1,requestId,command:'screenshot'})),requestId);
  }
  async action(payload: Record<string,unknown>) {
    if (!this.actionsAvailable) return false;
    const requestId = randomUUID(), value = await this.exchange(JSON.stringify({ ...payload,protocol: 1, requestId, command: 'action' }));
    if (value.requestId !== requestId || value.protocol !== 1 || value.collectorRevision!==SUPPORTED_COLLECTOR_REVISION) throw Error('Helper action outcome unavailable');
    if (value.actionStatus === 'rejected' && value.dispatched === false){
      if(value.error==='TARGET_CHANGED')throw new TargetChangedError('Vilox Helper TARGET_CHANGED before dispatch');
      const nativeCode=typeof value.error==='string'&&/^[A-Z0-9_]{1,80}$/.test(value.error)?value.error:'UNSPECIFIED';
      const maxTextLength=textLimit(value.maxTextLength);
      throw Object.assign(new ActionRejectedError('Vilox Helper rejected input before dispatch: '+nativeCode+(maxTextLength===undefined?'':` (native field capacity ${maxTextLength} UTF-16 code units)`)),{diagnostic:{nativeCode,...(maxTextLength===undefined?{}:{maxTextLength})}});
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
    while(this.channel.pending){const health=await this.health();if(health.collectorRevision!==SUPPORTED_COLLECTOR_REVISION)throw Error('Helper instance changed before native cleanup was confirmed');if(!health.busy&&this.channel.pending)throw this.recoveryError('Native request settlement is unconfirmed; idle health alone cannot release this request','request_settlement',this.channel.pending.requestId);if(health.busy){if(Date.now()>=end)throw Error('Helper native operation cleanup is unconfirmed');await new Promise(resolve=>setTimeout(resolve,50));}}
  }
  async read(options: { includeInvisible?: boolean; clearCache?: boolean } = {}): Promise<TreeSnapshot> {
    this.actionsAvailable = false; if (this.transportFailure) throw this.transportFailure; if (!await this.enabled()) throw Error('Vilox Helper unavailable: install and enable accessibility');
    try {
      await this.screenshotBackend();
      const requestId = randomUUID(), value = validateViloxSnapshot(await this.exchange(JSON.stringify({ protocol: 1, requestId, command: 'snapshot', includeInvisible: options.includeInvisible === true, scope: options.includeInvisible ? 'all' : 'active', ...(options.clearCache ? { clearCache: true } : {}) })), requestId);
      this.actionsAvailable = value.actionsAvailable === true;
      return { unlocked: value.unlocked === true, visibilityModel: value.visibilityModel, collectorTimings: value.collectorTimings, treeComplete: value.treeComplete === true, treeScope: value.treeScope ?? 'unknown', raw: redactAndroidTree(JSON.stringify(value), 'json'), format: 'json', source: value.collector === 'artemis' ? 'artemis-helper' : 'vilox-helper', elements: normalizeTree(value.hierarchy,true), deviceState: { appId: value.appId, width: value.screen.width, height: value.screen.height, rotation: value.screen.rotation, snapshotId: value.snapshotId, capturedAtMs: value.capturedAtMs }, warnings: completenessWarnings(value) };
    } catch (error) { if (error instanceof AndroidForwardOwnershipError) throw error; throw error; }
  }
  /** Explicit read-only fallback for continuously redrawing Android screens.
   * It never enables actions and never claims a complete native scope. */
  async readUiautomator(): Promise<TreeSnapshot> {
    const started=performance.now(),path=`/data/local/tmp/vilox-ui-${randomUUID()}.xml`;
    try{
      await this.transport.shell(['uiautomator','dump','--compressed',path],10000);
      const raw=(await this.transport.shell(['cat',path],10000)).toString();
      if(!raw.includes('<hierarchy'))throw Error('UIAutomator returned no hierarchy');
      const elements=parseUiAutomatorXml(raw);
      return{treeComplete:false,treeScope:'uiautomator-fallback',raw:redactAndroidTree(raw,'xml'),format:'xml',source:'uiautomator-fallback',elements,warnings:['Explicit UIAutomator fallback used; idle-free completeness is not proven'],collectorTimings:{fallbackMs:Math.round(performance.now()-started)}};
    }finally{try{await this.transport.shell(['rm','-f',path],5000);}catch{/* retain the read result; cleanup is device-local and best effort */}}
  }
  async close() {
    this.controlClosing=true;clearTimeout(this.heartbeat);await this.heartbeatWork;
    if(this.inFlight)throw this.recoveryError('Helper exchange is still in flight; retain its channel until it settles','close_admission');
    if(!this.forward)return;
    await this.quiesce();
    if(this.runState?.sessionId)await this.runCall('release');
    if(this.controlForward){await this.transport.adb(['forward','--remove',this.controlForward]);this.controlForward=undefined;}
    const forward=this.forward;await this.transport.adb(['forward','--remove',forward]);this.channel.phase='closed';await this.save();this.forward=undefined;this.forwardSocket=undefined;this.actionsAvailable=false;
  }
}
