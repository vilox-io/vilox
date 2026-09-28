import type {WebViewAction} from './webview.js';
import type {Action,Device,Observation,CaptureSink} from './contracts.js';

export interface Driver {
  device:Device;
  /** Supported mutations revalidate foreground/geometry before dispatch, even with a recent observation. */
  readonly validatesCurrentContext?:true;
  webview?(appId:string,action:WebViewAction):Promise<unknown>;
  runtimeContext?():Promise<Record<string,unknown>>;
  appIdentity?(appId:string):Promise<Record<string,unknown>>;
  launch(appId:string,coldStart?:boolean):Promise<void|{mode:'reused'|'activated'|'restarted'}>;
  observe(options?:{screenshot?:boolean;tree?:boolean}):Promise<Observation>;
  close?():Promise<void>;
  reconnect?(appId:string):Promise<void>;
  act(action:Action,observed:Observation):Promise<void>;
  startCapture(sink:CaptureSink,runId:string):Promise<()=>Promise<string[]>>;
}
export {ActionRejectedError} from './errors.js';
