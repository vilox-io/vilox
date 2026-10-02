import type {AppFilePushOptions,AppFilePushOutcome} from './app-file-upload-contract.js';
import type {AppFilePullOptions,AppFilePullOutcome,AppFilePullChunk} from './app-file-pull-contract.js';
import type {AppFileMutationOptions} from './app-file-mutations.js';
import type {AppFileMutationOutcome} from './app-file-mutation-ledger.js';
import type {Selector} from './locator.js';
import type {AppLogOptions,AppLogCapture} from './app-logs.js';
import type {AppFileOptions,AppFileCapture,AppFilePrepared,AppFileReleased} from './app-files-contract.js';
import type {WebViewAction} from './webview.js';
import type {Action,Device,Observation,CaptureSink} from './contracts.js';

export interface Driver {
  device:Device;
  /** Supported mutations revalidate foreground/geometry before dispatch, even with a recent observation. */
  readonly validatesCurrentContext?:true;
  /** Test runners that can take focus must restore the target App before a session. */
  readonly requiresLaunchForSession?:boolean;
  webview?(appId:string,action:WebViewAction):Promise<unknown>;
  logs?(appId:string,options:AppLogOptions,signal?:AbortSignal):Promise<AppLogCapture>;
  files?(appId:string,options:AppFileOptions,signal?:AbortSignal):Promise<AppFileCapture>;
  mutateFiles?(appId:string,options:AppFileMutationOptions,signal?:AbortSignal):Promise<AppFileMutationOutcome>;
  fileMutationOutcome?(appId:string,mutationId:string):Promise<AppFileMutationOutcome|undefined>;
  pendingFileMutations?(appId:string):Promise<AppFileMutationOutcome[]>;
  acknowledgeFileMutation?(appId:string,mutationId:string,acceptUnknown:true):Promise<AppFileMutationOutcome>;
  cleanupFilePush?(appId:string,transferId:string):Promise<AppFilePushOutcome>;
  pushFile?(appId:string,request:AppFilePushOptions,signal?:AbortSignal):Promise<AppFilePushOutcome>;
  filePushOutcome?(appId:string,transferId:string):Promise<AppFilePushOutcome|undefined>;
  pendingFilePushes?(appId:string):Promise<AppFilePushOutcome[]>;
  acknowledgeFilePush?(appId:string,transferId:string,acceptUnknown:true):Promise<AppFilePushOutcome>;
  pullFile?(appId:string,request:AppFilePullOptions,signal?:AbortSignal):Promise<AppFilePullOutcome>;
  filePullOutcome?(appId:string,transferId:string):Promise<AppFilePullOutcome|undefined>;
  pendingFilePulls?(appId:string):Promise<AppFilePullOutcome[]>;
  acknowledgeFilePull?(appId:string,transferId:string,acceptUnknown:true):Promise<AppFilePullOutcome>;
  readFilePullChunk?(appId:string,transferId:string,offset:string,maxBytes:number):Promise<AppFilePullChunk>;
  removeFilePullArtifact?(appId:string,transferId:string):Promise<AppFilePullOutcome>;
  recoverFileResources?():Promise<void>;
  prepareFiles?(appId:string,options:{timeoutMs?:number},signal?:AbortSignal):Promise<AppFilePrepared>;
  releaseFiles?(appId:string):Promise<AppFileReleased>;
  /** Reject a new operation while a previously failed cleanup still owns native resources. */
  assertQuiescent?():void;
  runtimeContext?(appId?:string):Promise<Record<string,unknown>>;
  /** Read-only failure evidence; historical exit records are attributed only with device-clock alignment. */
  diagnoseForeground?(expectedAppId:string,since:string):Promise<Record<string,unknown>>;
  /** strong requests installed binary bytes; unsupported proof must not fall back to versions. */
  appIdentity?(appId:string,options?:{strong?:boolean}):Promise<Record<string,unknown>>;
  launch(appId:string,coldStart?:boolean):Promise<void|{mode:'reused'|'activated'|'restarted'}>;
  observe(options?:{screenshot?:boolean;tree?:boolean;query?:Selector}):Promise<Observation>;
  close?():Promise<void>;
  reconnect?(appId:string):Promise<void>;
  act(action:Action,observed:Observation):Promise<void>;
  startCapture(sink:CaptureSink,runId:string):Promise<()=>Promise<string[]>>;
  /** Optional view-only source; caller must close it before releasing its device lease. */
  startPreview?(runId:string):Promise<()=>Promise<void>>;
}
export {ActionRejectedError} from './errors.js';
