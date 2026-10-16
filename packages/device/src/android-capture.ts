import {Adb,AdbServerClient,AdbNoneProtocolSpawner,type AdbNoneProtocolProcess} from '@yume-chan/adb';
import {AdbServerNodeTcpConnector} from '@yume-chan/adb-server-node-tcp';
import {AdbScrcpyClient,AdbScrcpyOptions3_3_3} from '@yume-chan/adb-scrcpy';
import {ScrcpyInstanceId,type ScrcpyMediaStreamPacket} from '@yume-chan/scrcpy';
import type {ReadableStream} from '@yume-chan/stream-extra';
import {z} from 'zod';
import {createHash,randomUUID} from 'node:crypto';
import {readFile} from 'node:fs/promises';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import {nativeAsset} from './native-assets.js';
import {FrameWaitTimeoutError,MjpegMultipartDecoder,type DeviceFrameSource,type DeviceFrame,type FrameRequest} from './frames.js';

interface CaptureTransport {adb(args:string[],timeout?:number):Promise<Buffer>;shell(args:string[],timeout?:number):Promise<Buffer>}
type Client=Awaited<ReturnType<typeof AdbScrcpyClient.start>>;
type PacketReader=ReturnType<ReadableStream<ScrcpyMediaStreamPacket>['getReader']>;
const version='3.3.3',serverHash='7e70323ba7f259649dd4acce97ac4fefbae8102b2c6d91e2e7be613fd5354be0';
const sha256=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
const startTime=(stat:string)=>{const end=stat.lastIndexOf(')');const value=stat.slice(end+1).trim().split(/\s+/)[19];if(end<0||!value||!/^\d+$/.test(value))throw Error('Native capture process start time is unavailable');return value;};
const CaptureRecord=z.object({id:z.string().uuid(),deviceId:z.string(),sessionId:z.string(),ownerPid:z.number().int().positive(),state:z.enum(['allocating','running','unresolved','closed']),version:z.literal(version),serverHash:z.literal(serverHash),remote:z.string(),scid:z.string().regex(/^[a-f0-9]{1,8}$/),pid:z.number().int().positive().optional(),startTime:z.string().regex(/^\d+$/).optional()}).strict();
async function processIdentity(transport:CaptureTransport,pid:number,scid:string,remote:string){
 const directory='/proc/'+pid;
 const state=async()=>(await transport.shell(['sh','-c','if test -d "$1"; then printf live; else printf absent; fi','vilox',directory])).toString();
 const live=await state();if(live==='absent')return undefined;if(live!=='live')throw Error('Native capture process state is unavailable');
 try{
  const command=(await transport.shell(['cat',directory+'/cmdline'])).toString().split('\0');
  // A shell's entire -c command is one argv value. Matching words from ps would
  // accidentally claim that launcher as a second capture process.
  const native=command.includes('com.genymobile.scrcpy.Server')&&command.includes('scid='+scid);
  const launcher=['sh','/system/bin/sh'].includes(command[0]!)&&command[1]==='-c'&&command[2]?.includes(remote)&&command[2]?.includes('com.genymobile.scrcpy.Server')&&command[2]?.includes('scid='+scid);
  if(!native&&!launcher)return null;
  const stamp=startTime((await transport.shell(['cat',directory+'/stat'])).toString());
  const current=(await transport.shell(['cat',directory+'/cmdline'])).toString().split('\0');
  if(current.length!==command.length||current.some((value,index)=>value!==command[index]))throw Error('Native capture process changed during verification');
  return{stamp,kind:native?'native' as const:'launcher' as const};
 }catch(error){if(await state()==='absent')return undefined;throw error;}
}
async function captureProcesses(transport:CaptureTransport,scid:string,remote:string){
 const rows=(await transport.shell(['ps','-A','-o','PID,ARGS'])).toString().split('\n').filter(row=>row.includes('com.genymobile.scrcpy.Server')&&row.split(/\s+/).includes('scid='+scid));
 const found:{pid:number;stamp:string;kind:'native'|'launcher'}[]=[];
 for(const row of rows){const pid=Number(row.trim().split(/\s+/)[0]);if(!Number.isSafeInteger(pid)||pid<=0)throw Error('Native capture PID is invalid');const identity=await processIdentity(transport,pid,scid,remote);if(identity)found.push({pid,...identity});}
 return found;
}
async function removeServer(transport:CaptureTransport,remote:string){
 const exists=(await transport.shell(['sh','-c','if test -e "$1"; then printf present; else printf absent; fi','vilox',remote])).toString();
 if(exists==='present'){if((await transport.shell(['sha256sum',remote])).toString().split(/\s+/)[0]!==serverHash)throw Error('Native capture file was replaced or incompletely staged');await transport.shell(['rm','-f',remote]);}
 else if(exists!=='absent')throw Error('Native capture file cleanup is unconfirmed');
}

/** One pinned native capture process. It owns no input channel or device settings. */
export class AndroidCaptureSession {
 readonly id=randomUUID();
 private readonly instance=ScrcpyInstanceId.random();
 private readonly scid:string;
 private readonly remote='/data/local/tmp/vilox-capture-'+this.id+'.jar';
 private adb?:Adb;
 client?:Client;
 private staged=false;
 private pid?:number;
 private stamp?:string;
 private closePromise?:Promise<void>;
 private output?:Promise<void>;
 private nativeProcess?:AdbNoneProtocolProcess;
 private constructor(readonly deviceId:string,private transport:CaptureTransport,private ownership?:DeviceOwnership){const scid=this.instance.toOptionValue();if(typeof scid!=='string'||!/^[a-f0-9]{1,8}$/.test(scid))throw Error('Native capture instance ID is invalid');this.scid=scid;}
 private save(state:string){return this.ownership?.store.put('native-captures',this.id,{id:this.id,deviceId:this.deviceId,sessionId:this.ownership.sessionId,ownerPid:process.pid,state,version,serverHash,remote:this.remote,scid:this.scid,pid:this.pid,startTime:this.stamp})??Promise.resolve();}
 static async open(deviceId:string,transport:CaptureTransport,ownership:DeviceOwnership|undefined,mode:'video'|'audio'){
  const capture=new AndroidCaptureSession(deviceId,transport,ownership);
  await capture.save('allocating');
  try{
   await ownership?.retainResource?.('android-capture:'+capture.id,()=>capture.close(),capture.id);
   const server=nativeAsset('scrcpy-server.jar');if(sha256(await readFile(server))!==serverHash)throw Error('Pinned Android capture server hash differs');
   const absent=(await transport.shell(['sh','-c','if test -e "$1"; then printf occupied; else printf absent; fi','vilox',capture.remote])).toString();
   if(absent!=='absent')throw Error('Native capture path is already occupied');
   capture.staged=true;await transport.adb(['push',server,capture.remote],30000);
   if((await transport.shell(['sha256sum',capture.remote])).toString().split(/\s+/)[0]!==serverHash)throw Error('Native capture server installation hash differs');
   const socket=process.env.ADB_SERVER_SOCKET;
   if(socket&&!/^tcp:(?:127\.0\.0\.1|localhost):\d+$/.test(socket))throw Error('Android continuous capture requires the same local TCP ADB server');
   const port=socket?Number(socket.slice(socket.lastIndexOf(':')+1)):5037;
   const backend=new AdbServerClient(new AdbServerNodeTcpConnector({host:'127.0.0.1',port}));
   const selected=(transport as CaptureTransport&{device?:{transportId?:string;connection?:{target:string}}}).device;const routed=selected?.connection?.target??selected?.transportId??deviceId;
   capture.adb=new Adb(await backend.createTransport({serial:routed}));
   const spawner=new AdbNoneProtocolSpawner(async(command,signal)=>capture.nativeProcess=await capture.adb!.subprocess.noneProtocol.spawn(command,signal));
   const options=new AdbScrcpyOptions3_3_3({scid:capture.instance,video:mode==='video',audio:mode==='audio',sendDeviceMeta:mode==='video',audioCodec:'raw',audioSource:'output',videoCodec:'h264',maxSize:0,maxFps:30,videoBitRate:8_000_000,control:false,clipboardAutosync:false,powerOn:false,powerOffOnClose:false,showTouches:false,stayAwake:false,cleanup:false,downsizeOnError:false,tunnelForward:true},{spawner});
   capture.client=await AdbScrcpyClient.start(capture.adb,capture.remote,options);
   // The client begins parsing eagerly. Observe rejection before slower PID
   // verification; consumers still await and report the original stream error.
   void capture.client.videoStream?.catch(()=>{});void capture.client.audioStream?.catch(()=>{});
   capture.output=(async()=>{const reader=capture.client!.output.getReader();try{while(!(await reader.read()).done){/* Drain native diagnostics without persisting screen or clipboard data. */}}finally{reader.releaseLock();}})();void capture.output.catch(()=>{});
   await capture.findProcess();if(!capture.pid)throw Error('Native capture process exited during startup');
   await capture.save('running');return capture;
  }catch(error){try{await capture.close();}catch(cleanup){throw new AggregateError([error,cleanup],'Android capture startup and cleanup failed');}throw error;}
 }
 private async findProcess(){
  const found=(await captureProcesses(this.transport,this.scid,this.remote)).filter(process=>process.kind==='native');
  if(found.length>1)throw Error('Native capture process ownership is ambiguous');
  if(found[0]){this.pid=found[0].pid;this.stamp=found[0].stamp;}
 }
 private async identity(){
  if(!this.pid)return undefined;
  const identity=await processIdentity(this.transport,this.pid,this.scid,this.remote);
  if(identity===null||identity?.kind==='launcher')throw Error('Native capture process identity changed');return identity?.stamp;
 }
 static async restoreAbandoned(deviceId:string,reference:string,ownership:Pick<DeviceOwnership,'store'|'sessionId'|'deviceId'>,ownerPid:number,transport:CaptureTransport){
  const record=CaptureRecord.parse(await ownership.store.get('native-captures',reference));
  if(record.id!==reference||record.sessionId!==ownership.sessionId||record.deviceId!==deviceId||ownership.deviceId!==deviceId||record.ownerPid!==ownerPid||record.remote!=='/data/local/tmp/vilox-capture-'+reference+'.jar')throw Error('Native capture recovery ownership differs');
  if(record.state==='closed')return true;
  // Cold recovery only releases a proven-ended native capture. No persisted
  // PID, process name, or shell launcher is ever used as a kill target.
  if((await captureProcesses(transport,record.scid,record.remote)).length)return false;
  await removeServer(transport,record.remote);
  if((await captureProcesses(transport,record.scid,record.remote)).length)throw Error('Native capture reappeared during recovery');
  await ownership.store.put('native-captures',reference,{...record,state:'closed'});return true;
 }
 close(){if(this.closePromise)return this.closePromise;const pending=this.finishClose();this.closePromise=pending;void pending.catch(()=>{if(this.closePromise===pending)this.closePromise=undefined;});return pending;}
 private async finishClose(){
  const errors:unknown[]=[];try{if(this.client)await this.client.close();else await this.nativeProcess?.kill();}catch(error){errors.push(error);}
  try{
   if(this.nativeProcess&&!this.pid)await this.findProcess();
   if(this.pid){const identity=await this.identity();if(identity&&identity!==this.stamp)throw Error('Native capture PID was replaced');
    if(identity){await this.transport.shell(['kill','-TERM',String(this.pid)]);const deadline=performance.now()+3000;while(await this.identity()){if(performance.now()>=deadline)throw Error('Native capture process close is unconfirmed');await new Promise(resolve=>setTimeout(resolve,50));}}
   }
   const deadline=performance.now()+3000;
   while((await captureProcesses(this.transport,this.scid,this.remote)).length){if(performance.now()>=deadline)throw Error('Native capture launcher close is unconfirmed');await new Promise(resolve=>setTimeout(resolve,50));}
  }catch(error){errors.push(error);}
  try{await this.adb?.close();}catch(error){errors.push(error);}
  if(errors.length){await this.save('unresolved');throw new AggregateError(errors,'Native Android capture cleanup is unconfirmed');}
  if(this.staged)await removeServer(this.transport,this.remote);
  await this.save('closed');
 }
}

/** Decoded native video frames, separate from the guarded PNG observation transaction. */
export class AndroidVideoFrameSource implements DeviceFrameSource {
 readonly mode='continuous' as const;
 readonly source='android-scrcpy-h264';
 private current?:DeviceFrame;
 private sequence=0;
 private closed=false;
 private failure?:Error;
 private decoder?:OwnedNativeProcess;
 private feeding?:Promise<void>;
 private reader?:PacketReader;
 private closePromise?:Promise<void>;
 private readonly waiters=new Set<{after:number;finish:(error?:Error,frame?:DeviceFrame)=>void}>();
 private constructor(readonly deviceId:string,private capture:AndroidCaptureSession){}
 static async open(deviceId:string,transport:CaptureTransport,ownership?:DeviceOwnership){
  const capture=await AndroidCaptureSession.open(deviceId,transport,ownership,'video'),source=new AndroidVideoFrameSource(deviceId,capture);
  try{
   const native=await capture.client!.videoStream;if(!native)throw Error('Native Android video stream is unavailable');
   source.decoder=await OwnedNativeProcess.start(process.env.VILOX_FFMPEG_PATH??'ffmpeg',['-nostdin','-hide_banner','-loglevel','error','-probesize','32768','-analyzeduration','0','-flags','low_delay','-f','h264','-i','pipe:0','-an','-c:v','mjpeg','-q:v','2','-f','mpjpeg','pipe:1'],{stdio:['pipe','pipe','pipe']},ownership,'scrcpy_decoder_'+capture.id);
   const parser=new MjpegMultipartDecoder();
   source.decoder.child.stdout!.on('data',(chunk:Buffer)=>{try{for(const bytes of parser.push(chunk))source.publish(bytes);}catch(error){source.fail(error);}});
   source.decoder.child.stderr!.resume();source.decoder.child.on('error',error=>source.fail(error));
   source.decoder.child.on('close',()=>{if(!source.closed)source.fail(Error('Android video decoder ended'));});
   source.feeding=(async()=>{const reader=source.reader=native.stream.getReader();try{
    for(;;){const packet=await reader.read();if(packet.done)break;const bytes=packet.value.data;if(bytes.byteLength>8*1024*1024)throw Error('Native video packet exceeds the limit');
     if(source.closed)break;await new Promise<void>((resolve,reject)=>source.decoder!.child.stdin!.write(bytes,error=>error?reject(error):resolve()));}
    if(!source.closed)throw Error('Native Android video stream ended');
   }finally{reader.releaseLock();source.reader=undefined;}})();void source.feeding.catch(error=>source.fail(error));
   await source.next({timeoutMs:15000});return source;
  }catch(error){try{await source.close();}catch(cleanup){throw new AggregateError([error,cleanup],'Android video startup and cleanup failed');}throw error;}
 }
 private publish(bytes:Buffer){if(this.closed||this.failure)return;const frame={sequence:++this.sequence,receivedAt:new Date().toISOString(),mimeType:'image/jpeg' as const,bytes};this.current=frame;for(const waiter of [...this.waiters])if(frame.sequence>waiter.after)waiter.finish(undefined,frame);}
 private fail(error:unknown){if(this.closed)return;this.current=undefined;this.failure??=error instanceof Error?error:Error(String(error));for(const waiter of [...this.waiters])waiter.finish(this.failure);}
 latest(){return this.closed||this.failure?undefined:this.current;}
 next(request:FrameRequest={}):Promise<DeviceFrame>{
  if(this.closed||this.failure)return Promise.reject(this.failure??Error('Android video source is closed'));
  if(request.signal?.aborted)return Promise.reject(request.signal.reason??Error('Frame request aborted'));
  const after=request.afterSequence??this.sequence,timeout=request.timeoutMs??3000;
  if(!Number.isSafeInteger(after)||after<0||after>this.sequence||!Number.isSafeInteger(timeout)||timeout<1||timeout>30000)return Promise.reject(Error('Invalid frame sequence or timeout'));
  if(this.current&&this.current.sequence>after)return Promise.resolve(this.current);
  if(this.waiters.size>=8)return Promise.reject(Error('Too many frame consumers'));
  return new Promise((resolve,reject)=>{
   let timer:ReturnType<typeof setTimeout>;const aborted=()=>waiter.finish(request.signal?.reason instanceof Error?request.signal.reason:Error('Frame request aborted'));
   const waiter={after,finish:(error?:Error,frame?:DeviceFrame)=>{if(!this.waiters.delete(waiter))return;clearTimeout(timer);request.signal?.removeEventListener('abort',aborted);if(error)reject(error);else resolve(frame!);}};
   this.waiters.add(waiter);timer=setTimeout(()=>waiter.finish(new FrameWaitTimeoutError(this.deviceId,this.source,after,timeout)),timeout);request.signal?.addEventListener('abort',aborted,{once:true});if(request.signal?.aborted)aborted();
  });
 }
 close(){if(this.closePromise)return this.closePromise;const pending=this.finishClose();this.closePromise=pending;void pending.catch(()=>{if(this.closePromise===pending)this.closePromise=undefined;});return pending;}
 private async finishClose(){
  this.closed=true;this.current=undefined;for(const waiter of [...this.waiters])waiter.finish(Error('Android video source closed'));
  const errors:unknown[]=[];try{await this.reader?.cancel();}catch(error){errors.push(error);}
  try{await this.capture.close();}catch(error){errors.push(error);}
  try{await this.decoder?.stop();}catch(error){errors.push(error);}
  await this.feeding?.catch(()=>{});if(errors.length)throw new AggregateError(errors,'Android video cleanup failed');
 }
}

/** Bounded native PCM measurement. The source is whole-device playback, not one App. */
export async function androidAudioProbe(deviceId:string,transport:CaptureTransport,ownership:DeviceOwnership|undefined,options:{durationMs:number;bucketMs:number},signal?:AbortSignal){
 signal?.throwIfAborted();
 const sdk=Number((await transport.shell(['getprop','ro.build.version.sdk'])).toString().trim());
 if(!Number.isSafeInteger(sdk)||sdk<30)throw Error('Native playback audio requires Android 11 or newer');
 const capture=await AndroidCaptureSession.open(deviceId,transport,ownership,'audio');
 let failure:unknown,result:unknown,reader:PacketReader|undefined;
 try{
  const audio=await capture.client!.audioStream;
  if(!audio||audio.type!=='success'||audio.codec.optionValue!=='raw')throw Error('Native PCM playback capture is unavailable');
  reader=audio.stream.getReader();const started=performance.now(),deadline=started+options.durationMs;
  // Fixed by scrcpy 3.3.3 AudioConfig: 48 kHz, stereo, signed PCM16.
  const captureStartedAt=new Date().toISOString(),sampleRate=48000,channels=2,bucketSamples=sampleRate*channels*options.bucketMs/1000;
  const buckets:{index:number;sampleOffset:number;samples:number;rms:number;peak:number}[]=[];
  let total=0,count=0,sum=0,peak=0,pending=Buffer.alloc(0);
  const flush=()=>{if(count){buckets.push({index:buckets.length,sampleOffset:total-count,samples:count,rms:Math.sqrt(sum/count),peak});count=0;sum=0;peak=0;}};
  try{
   while(performance.now()<deadline){
    signal?.throwIfAborted();
    const remaining=deadline-performance.now();if(remaining<=0)break;
    let timer:ReturnType<typeof setTimeout>|undefined,abort:(()=>void)|undefined;
    const limit=new Promise<null>((resolve,reject)=>{timer=setTimeout(()=>resolve(null),remaining);if(signal){abort=()=>reject(signal.reason??Error('Audio capture aborted'));signal.addEventListener('abort',abort,{once:true});if(signal.aborted)abort();}});
    let packet;
    try{packet=await Promise.race([reader.read(),limit]);}finally{clearTimeout(timer);if(abort)signal?.removeEventListener('abort',abort);}
    if(packet===null)break;if(packet.done)throw Error('Native audio stream ended before the requested window');
    if(packet.value.type!=='data')continue;
    const bytes=Buffer.from(packet.value.data);if(bytes.length>8*1024*1024)throw Error('Native PCM packet exceeds the limit');
    pending=Buffer.concat([pending,bytes]);const complete=pending.length-pending.length%2;
    for(let offset=0;offset<complete;offset+=2){const amplitude=pending.readInt16LE(offset)/32768;sum+=amplitude*amplitude;peak=Math.max(peak,Math.abs(amplitude));count++;total++;if(count===bucketSamples)flush();}
    pending=Buffer.from(pending.subarray(complete));
   }
   signal?.throwIfAborted();flush();if(!total||pending.length)throw Error('Native PCM capture is empty or incomplete');
   result={source:'android-scrcpy-device-output',appBound:false,scope:'device-output',captureStartedAt,captureEndedAt:new Date().toISOString(),requestedDurationMs:options.durationMs,receivedDurationMs:performance.now()-started,sampleRate,channels,encoding:'pcm-s16le',samples:total,sampleDurationMs:total/channels/sampleRate*1000,buckets,notes:['Measures device playback, including other audible Apps; DRM or excluded playback may not be captured.','Bucket times are derived from PCM sample counts; host receipt time is not a device clock.']};
   }finally{await reader.cancel();}
 }catch(error){failure=error;}
 try{await capture.close();}catch(cleanup){throw new AggregateError(failure?[failure,cleanup]:[cleanup],'Native audio capture cleanup failed');}finally{reader?.releaseLock();}
 if(failure)throw failure;return result;
}
