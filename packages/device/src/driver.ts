import {UnsupportedDeviceOperation} from './errors.js';
import type {SystemRequest} from './system-operations.js';
import type {AppLogOptions,AppLogCapture} from './app-logs.js';
import type {WebViewAction} from './webview.js';
import type {Action,Device,Observation,CaptureSink} from './contracts.js';
import type {DeviceFrameSource} from './frames.js';
import type {Recording} from './recording.js';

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

/** The only platform boundary Vela's automation core uses. */
export interface Driver{
  device:Device;
  readonly platformTransport?:AndroidTransport;
  initializeOwnership?():Promise<void>;
  prepare?():Promise<void>;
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
  launch(appId:string,coldStart?:boolean):Promise<void|{mode:'reused'|'activated'|'restarted'}>;
  observe(options?:{screenshot?:boolean;tree?:boolean;completeTree?:boolean}):Promise<Observation>;
  openFrameSource?():Promise<DeviceFrameSource>;
  act(action:Action,observed:Observation):Promise<void>;
  reconnect?(appId:string):Promise<void>;
  close?():Promise<void>;
  createRecording(sink:CaptureSink,runId:string):Recording;
}
export {ActionRejectedError} from './errors.js';
