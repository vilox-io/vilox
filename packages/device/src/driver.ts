import type {ObservationOptions} from './observation-contract.js';
import {UnsupportedDeviceOperation} from './errors.js';
import type {SystemRequest} from './system-operations.js';
import type {AppLogOptions,AppLogCapture} from './app-logs.js';
import type {WebViewAction} from './webview.js';
import type {Action,Device,Observation,CaptureSink} from './contracts.js';
import type {DeviceFrameSource} from './frames.js';
import type {Recording} from './recording.js';
import type {AndroidChannelState,AndroidChannelReconcileInput,AndroidChannelReceipt} from './android-channel.js';
import type {RunControlState,RunTask} from './run-control.js';

export interface AndroidTransport {
  readonly platform:'android';
  adb(args:string[],timeout?:number):Promise<Buffer>;
  shell(args:string[],timeout?:number):Promise<Buffer>;
}
/** Require an explicitly supplied native port; a platform label is not a transport. */
export function requireAndroidTransport(driver:Driver):AndroidTransport {
  const port=driver.platformTransport;
  if(port?.platform!=='android')throw new UnsupportedDeviceOperation('Android native transport is unavailable');
  return port;
}

/** Admission deadline for a composite action; in-flight native work must settle. */
export interface ActionExecutionOptions {readonly deadline:number;readonly signal?:AbortSignal;}

/** The only platform boundary Vilox's automation core uses. */
export interface Driver{
  device:Device;
  readonly platformTransport?:AndroidTransport;
  initializeOwnership?():Promise<void>;
  readonly controlSignal?:AbortSignal;
  runTask?(task:RunTask):Promise<void>;
  runStatus?():RunControlState|undefined;
  runHistory?():Promise<RunControlState>;
  reconnectWireless?(address:string):Promise<void>;
  prepare?():Promise<void>;
  /** Fresh native readiness identity; no cached health or App launch. */
  preparationIdentity?():Promise<Record<string,unknown>>;
  readonly validatesCurrentContext?:true;
  readonly recordingSupported?:boolean;
  webview?(appId:string,action:WebViewAction):Promise<unknown>;
  logs?(appId:string,options:AppLogOptions,signal?:AbortSignal):Promise<AppLogCapture>;
  runtimeContext?(appId?:string):Promise<Record<string,unknown>>;
  diagnoseForeground?(expectedAppId:string,since:string):Promise<Record<string,unknown>>;
  appIdentity?(appId:string,options?:{strong?:boolean}):Promise<Record<string,unknown>>;
  foreground?():Promise<{appId:string}>;
  openTunnel?(hostPort:number,devicePort:number):Promise<{address:string;close():Promise<void>}>;
  system?(request:SystemRequest,signal?:AbortSignal):Promise<unknown>;
  terminate?(appId:string):Promise<void>;
  /** Connect to the exact current native window without launching or activating its App. */
  attach?(appId:string,options?:ObservationOptions):Promise<void|Observation>;
  launch(appId:string,coldStart?:boolean):Promise<void|{mode:'reused'|'activated'|'restarted'}>;
  observe(options?:ObservationOptions):Promise<Observation>;
  openFrameSource?():Promise<DeviceFrameSource>;
  act(action:Action,observed:Observation,execution?:ActionExecutionOptions):Promise<void>;
  reconnect?(appId:string):Promise<void>;
  /** Memory/durable facts only; no native acquisition or pairing. */
  connectionState?():AndroidChannelState;
  /** Explicit same-owner, health-only reconciliation. No business request replay. */
  reconcileConnection?(input:AndroidChannelReconcileInput):Promise<AndroidChannelReceipt>;
  close?():Promise<void>;
  createRecording(sink:CaptureSink,runId:string):Recording;
}
export {ActionRejectedError} from './errors.js';
