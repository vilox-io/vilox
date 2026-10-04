import {AppFilePushRequest,AppFileSourceSpec,AppFileSourceChunk,type AppFilePushOutcome,type AppFileSourceStatus} from './app-file-upload-contract.js';
import {AppFilePullRequest,type AppFilePullOutcome,type AppFilePullChunk} from './app-file-pull-contract.js';
import {AppFileMutationRequest} from './app-file-mutations.js';
import type {AppFileMutationOutcome} from './app-file-mutation-ledger.js';
import {AppLogRequest,type AppLogCapture} from './app-logs-contract.js';
import {AppFileRequest,type AppFileCapture,type AppFilePrepared,type AppFileReleased} from './app-files-contract.js';
import type {z} from 'zod';
import {DeviceClient,connectDeviceRuntime} from './client.js';
import {id} from './identity.js';
import {validateDeviceCall} from './operations.js';
import {SelectorSchema,type Selector} from './locator.js';
import type {OpenDeviceSession,SnapshotOptions,WaitCondition,BatchRequest,SemanticAction,DeviceSessionInfo,OperationReceipt,RuntimeSnapshot} from './runtime-contract.js';
import type {WebViewAction,WebViewResultFor} from './webview.js';

export class DeviceOperationError extends Error {
  constructor(readonly receipt:OperationReceipt){super(receipt.error??`Device operation ${receipt.status}`);this.name='DeviceOperationError';}
}

export class DeviceSessionClient {
  private closed?:DeviceSessionInfo;
  private closing?:Promise<DeviceSessionInfo>;
  constructor(readonly client:DeviceClient,readonly info:DeviceSessionInfo,private ownsClient=false){}
  private async execute<T>(method:string,input:unknown,requestId=id('request')):Promise<{receipt:OperationReceipt;value:T}>{
    if(this.closed||this.closing)throw Error('Device session has closed or is closing');
    const receipt=await this.client.call<OperationReceipt>(method,validateDeviceCall(method,{sessionId:this.info.id,requestId,input}));
    if(receipt.status!=='completed')throw new DeviceOperationError(receipt);
    return{receipt,value:receipt.result as T};
  }
  async snapshot(options:Partial<z.input<typeof SnapshotOptions>>={}){return(await this.execute<RuntimeSnapshot>('snapshot',options)).value;}
  /** Explicit intent ID and the actual runtime receipt. */
  async snapshotWithReceipt(options:Partial<z.input<typeof SnapshotOptions>>,requestId:string){return this.execute<RuntimeSnapshot>('snapshot',options,requestId);}
  async act(snapshotId:string,action:z.input<typeof SemanticAction>,options:{requestId?:string;observeAfter?:boolean}={}){
    return this.execute<{dispatched:true;observation?:RuntimeSnapshot}>('act',{snapshotId,action,observeAfter:options.observeAfter??true},options.requestId);
  }
  async wait(condition:z.input<typeof WaitCondition>){return(await this.execute<RuntimeSnapshot>('wait',condition)).value;}
  /** No history lookup or replay. Rejected waits retain their actual DeviceOperationError receipt. */
  async waitWithReceipt(condition:z.input<typeof WaitCondition>,requestId:string){return this.execute<RuntimeSnapshot>('wait',condition,requestId);}
  async batch(request:z.input<typeof BatchRequest>,requestId?:string){return this.execute<{steps:unknown[];observation:RuntimeSnapshot}>('batch',request,requestId);}
  async webview<A extends WebViewAction>(action:A,options:{requestId?:string}={}){return this.execute<WebViewResultFor<A>>('webview',{action},options.requestId);}
  async logs(options:Partial<z.input<typeof AppLogRequest>>={},requestId?:string){return this.execute<AppLogCapture>('logs',options,requestId);}
  async cancelLogs(captureId:string){return this.client.call<{captureId:string;cancelRequested:true}>('logs_cancel',{sessionId:this.info.id,captureId});}
  async files(request:z.input<typeof AppFileRequest>,requestId?:string){return this.execute<AppFileCapture>('files',{request},requestId);}
  async mutateFiles(request:z.input<typeof AppFileMutationRequest>,requestId?:string){return this.execute<AppFileMutationOutcome>('files_mutate',{request},requestId);}
  async pendingFileMutations(requestId?:string){return this.execute<{outcomes:AppFileMutationOutcome[]}>('files_pending',{},requestId);}
  async fileMutationOutcome(mutationId:string,requestId?:string){return this.execute<{outcome?:AppFileMutationOutcome}>('files_outcome',{mutationId},requestId);}
  async acknowledgeFileMutation(mutationId:string,acceptUnknown:true,requestId?:string){return this.execute<AppFileMutationOutcome>('files_ack',{mutationId,acceptUnknown},requestId);}
  async stageFile(file:string,options:{sourceId?:string;signal?:AbortSignal}={}){return(await import('./app-file-source-client.js')).stageAppFileSource(this,file,options);}
  async beginFileSource(input:z.input<typeof AppFileSourceSpec>,requestId?:string){return this.execute<AppFileSourceStatus>('files_source_begin',input,requestId);}
  async writeFileSource(input:z.input<typeof AppFileSourceChunk>,requestId?:string){return this.execute<AppFileSourceStatus>('files_source_write',input,requestId);}
  async sealFileSource(sourceId:string,requestId?:string){return this.execute<AppFileSourceStatus>('files_source_seal',{sourceId},requestId);}
  async fileSourceStatus(sourceId:string,requestId?:string){return this.execute<{source?:AppFileSourceStatus}>('files_source_status',{sourceId},requestId);}
  async removeFileSource(sourceId:string,requestId?:string){return this.execute<AppFileSourceStatus>('files_source_remove',{sourceId},requestId);}
  async pushFile(request:z.input<typeof AppFilePushRequest>,requestId?:string){return this.execute<AppFilePushOutcome>('files_push',{request},requestId);}
  async pendingFilePushes(requestId?:string){return this.execute<{outcomes:AppFilePushOutcome[]}>('files_push_pending',{},requestId);}
  async filePushOutcome(transferId:string,requestId?:string){return this.execute<{outcome?:AppFilePushOutcome}>('files_push_outcome',{transferId},requestId);}
  async cleanupFilePush(transferId:string,requestId?:string){return this.execute<AppFilePushOutcome>('files_push_cleanup',{transferId},requestId);}
  async acknowledgeFilePush(transferId:string,acceptUnknown:true,requestId?:string){return this.execute<AppFilePushOutcome>('files_push_ack',{transferId,acceptUnknown},requestId);}
  async pullFile(request:z.input<typeof AppFilePullRequest>,requestId?:string){return this.execute<AppFilePullOutcome>('files_pull',{request},requestId);}
  async pendingFilePulls(requestId?:string){return this.execute<{outcomes:AppFilePullOutcome[]}>('files_pull_pending',{},requestId);}
  async filePullOutcome(transferId:string,requestId?:string){return this.execute<{outcome?:AppFilePullOutcome}>('files_pull_outcome',{transferId},requestId);}
  async acknowledgeFilePull(transferId:string,acceptUnknown:true,requestId?:string){return this.execute<AppFilePullOutcome>('files_pull_ack',{transferId,acceptUnknown},requestId);}
  async readFilePullChunk(transferId:string,offset:string,maxBytes:number,requestId?:string){return this.execute<AppFilePullChunk>('files_pull_chunk',{transferId,offset,maxBytes},requestId);}
  async removeFilePullArtifact(transferId:string,requestId?:string){return this.execute<AppFilePullOutcome>('files_pull_remove',{transferId},requestId);}
  async prepareFiles(options:{timeoutMs?:number}={},requestId?:string){return this.execute<AppFilePrepared>('files_prepare',options,requestId);}
  async releaseFiles(requestId?:string){return this.execute<AppFileReleased>('files_release',{},requestId);}
  locator(selector:Selector){return new DeviceLocator(this,SelectorSchema.parse(selector));}
  async recover(options:{timeoutMs?:number}={}){return(await this.execute<{observation:RuntimeSnapshot;replayedActions:0}>('recover',options)).value;}
  async image(snapshotId:string){return this.client.call<{mimeType:'image/png';data:string;sha256:string}>('image',{sessionId:this.info.id,snapshotId});}
  async cancel(options:{timeoutMs?:number}={}){return this.client.call('cancel',{sessionId:this.info.id},options.timeoutMs??150000);}
  async history(){return this.client.call<OperationReceipt[]>('history',{sessionId:this.info.id});}
  async close(){
    if(this.closed)return this.closed;
    if(this.closing)return this.closing;
    this.closing=(async()=>{
      const closed=await this.client.call<DeviceSessionInfo>('close',{sessionId:this.info.id});
      this.closed=closed;
      if(this.ownsClient)this.client.close();
      return closed;
    })();
    try{return await this.closing;}finally{this.closing=undefined;}
  }
}

/** Selectors are evaluated by the owned runtime at execution time, not saved coordinates. */
export class DeviceLocator {
  constructor(private session:DeviceSessionClient,readonly selector:Selector){}
  tap(options:{timeoutMs?:number;requestId?:string}={}){return this.session.batch({steps:[{kind:'tap',selector:this.selector,timeoutMs:options.timeoutMs??5000}]},options.requestId);}
  fill(text:string,options:{timeoutMs?:number;requestId?:string}={}){return this.session.batch({steps:[{kind:'fill',selector:this.selector,text,timeoutMs:options.timeoutMs??5000}]},options.requestId);}
  wait(options:Omit<z.input<typeof WaitCondition>,'selector'>={}){return this.session.wait({...options,selector:this.selector});}
}

export async function openDeviceSession(root:string,input:z.input<typeof OpenDeviceSession>){
  const params=validateDeviceCall('open',input);
  const client=await connectDeviceRuntime(root);
  try{const info=await client.call<DeviceSessionInfo>('open',params);return new DeviceSessionClient(client,info,true);}
  catch(error){client.close();throw error;}
}

export {deviceDoctor,prepareAndroidDevice} from './prepare.js';
export {WebViewAction,WebViewResult} from './webview.js';
export type {WebViewResultFor} from './webview.js';

export {AppLogRequest} from './app-logs-contract.js';
export type {AppLogOptions,AppLogCapture} from './app-logs-contract.js';
export {AppFileRequest,AppFileResult,AppFilePreparationOptions,AppFilePreparation,AppFileRelease} from './app-files-contract.js';
export type {AppFileOptions,AppFileCapture,AppFilePrepared,AppFileReleased} from './app-files-contract.js';

export {AppFileMutationRequest,AppFileMutationId} from './app-file-mutations.js';
export type {AppFileMutationOptions} from './app-file-mutations.js';
export {AppFileMutationOutcome} from './app-file-mutations.js';

export {AppFileTransferId,AppFileByteCount,AppFilePullRequest,AppFilePullOutcome,AppFilePullChunkRequest,AppFilePullChunk} from './app-file-pull-contract.js';
export type {AppFilePullOptions} from './app-file-pull-contract.js';

export {AppFilePushRequest,AppFilePushOutcome,AppFileSourceSpec,AppFileSourceChunk,AppFileSourceStatus,AppFileSourceId} from './app-file-upload-contract.js';
export type {AppFilePushOptions} from './app-file-upload-contract.js';
