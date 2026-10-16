import {mkdir,open,stat} from 'node:fs/promises';
import path from 'node:path';
import {createHash} from 'node:crypto';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import {id} from './identity.js';
import type {CaptureSink} from './contracts.js';
import type {DeviceFrameSource,DeviceFrame} from './frames.js';
import type {Recording,RecordingResult} from './recording.js';

function dimensions(frame:DeviceFrame){
 const bytes=frame.bytes;let width=0,height=0;
 if(frame.mimeType==='image/png'&&bytes.length>=24){width=bytes.readUInt32BE(16);height=bytes.readUInt32BE(20);}
 else if(frame.mimeType==='image/jpeg')for(let offset=2;offset+3<bytes.length;){
  if(bytes[offset++]!==255)throw new Error('Invalid JPEG marker');while(bytes[offset]===255)offset++;
  const marker=bytes[offset++];if(marker===0xda||marker===0xd9)break;
  const length=bytes.readUInt16BE(offset);if(length<2||offset+length>bytes.length)throw new Error('Truncated JPEG header');
  if(marker!>=0xc0&&marker!<=0xcf&&![0xc4,0xc8,0xcc].includes(marker!)){if(length<7)throw new Error('Invalid JPEG dimensions');height=bytes.readUInt16BE(offset+3);width=bytes.readUInt16BE(offset+5);break;}offset+=length;
 }
 if(!width||!height||width*height>64*1024*1024)throw new Error('Recording frame dimensions are unavailable or exceed the pixel budget');return{width,height};
}

/** Encodes timestamped source frames; snapshot sampling is explicit in the receipt. */
export class FrameRecording implements Recording {
 private readonly controller=new AbortController();
 private source?:DeviceFrameSource;
 private encoder?:OwnedNativeProcess;
 private journal?:Awaited<ReturnType<typeof open>>;
 private pump?:Promise<void>;
 private stopping?:Promise<RecordingResult>;
 private result?:RecordingResult;
 private evidence?:{result:RecordingResult;name:string;contents:string;blob?:string};
 private failure?:unknown;
 private frame?:DeviceFrame;
 private startedAt=0;private frames=0;private skippedFrames=0;private stderr='';
 private encoderFinalized=false;
 private sourceClosed=false;
 private started=false;
 private readonly prefix:string;
 constructor(private sink:CaptureSink,private runId:string,private sourceFactory:()=>Promise<DeviceFrameSource>,private ownership?:DeviceOwnership){this.prefix=`artifacts/${runId}/${id('recording')}`;}
 async start(){
  if(this.started||this.controller.signal.aborted)throw new Error('Recording cannot be restarted');this.started=true;
  try{
   this.source=await this.sourceFactory();
   const first=await this.source.next({timeoutMs:15000,signal:this.controller.signal});
   await mkdir(path.dirname(this.sink.file(this.prefix)),{recursive:true,mode:0o700});
   this.journal=await open(this.sink.file(this.prefix+'.frames.jsonl'),'wx',0o600);
   const codec=first.mimeType==='image/png'?'png':'mjpeg';
   const size=dimensions(first),width=Math.ceil(size.width/2)*2,height=Math.ceil(size.height/2)*2;
   this.encoder=await OwnedNativeProcess.start(process.env.VILOX_FFMPEG_PATH??'ffmpeg',['-hide_banner','-loglevel','error','-n','-use_wallclock_as_timestamps','1','-f','image2pipe','-vcodec',codec,'-i','pipe:0','-an','-vf',`scale=${width}:${height}:force_original_aspect_ratio=decrease:force_divisible_by=2,pad=${width}:${height}:(ow-iw)/2:(oh-ih)/2,setpts=PTS-STARTPTS`,'-c:v','libx264','-preset','ultrafast','-pix_fmt','yuv420p','-fps_mode','vfr','-movflags','+faststart',this.sink.file(this.prefix+'.mp4')],{stdio:['pipe','ignore','pipe']},this.ownership,'video_encoder_'+path.basename(this.prefix));
   this.encoder.child.stdin!.on('error',error=>{this.failure??=error;});
   this.encoder.child.stderr!.on('data',chunk=>{this.stderr=(this.stderr+chunk.toString()).slice(-2048);});
   this.startedAt=Date.now();await this.write(first);
   await this.sink.event(this.runId,'capture_started',{source:this.source.source,mode:this.source.mode,encoding:'h264',frameJournal:this.prefix+'.frames.jsonl'});
   this.pump=this.collect();void this.pump.catch(error=>{this.failure??=error;});
  }catch(error){this.failure=error;throw error;}
 }
 private async write(frame:DeviceFrame,hold=false){
  if(!Number.isSafeInteger(frame.sequence)||frame.sequence<1||!Number.isFinite(Date.parse(frame.receivedAt)))throw new Error('Recording source returned an invalid frame identity');
  if(!hold&&this.frame&&frame.sequence<=this.frame.sequence)throw new Error('Recording source returned an old frame');
  if(this.frame&&this.frame.mimeType!==frame.mimeType)throw new Error('Recording frame format changed');const size=dimensions(frame);
  const writtenAt=new Date().toISOString();
  await new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(new Error('Video encoder backpressure exceeded 10 seconds')),10000);this.encoder!.child.stdin!.write(frame.bytes,error=>{clearTimeout(timer);error?reject(error):resolve();});});
  await this.journal!.write(JSON.stringify({sequence:frame.sequence,receivedAt:frame.receivedAt,writtenAt,...size,sha256:createHash('sha256').update(frame.bytes).digest('hex'),...(hold?{terminalHold:true}:{})})+'\n');
  if(!hold&&this.frame)this.skippedFrames+=frame.sequence-this.frame.sequence-1;
  this.frame=frame;if(!hold)this.frames++;
 }
 private async collect(){
  while(!this.controller.signal.aborted){
   let frame:DeviceFrame;
   try{
    if(this.source!.mode==='snapshot')await new Promise<void>(resolve=>{const done=()=>{clearTimeout(timer);this.controller.signal.removeEventListener('abort',done);resolve();},timer=setTimeout(done,1000);this.controller.signal.addEventListener('abort',done,{once:true});});
    if(this.controller.signal.aborted)break;
    const read=()=>this.source!.next({afterSequence:this.frame!.sequence,timeoutMs:15000,signal:this.controller.signal});
    frame=await(this.source!.mode==='snapshot'&&this.ownership?.schedule?this.ownership.schedule(read):read());
   }catch(error){if(!this.controller.signal.aborted)this.failure??=error;break;}
   try{await this.write(frame);}catch(error){this.failure??=error;break;}
  }
 }
 quiesce(){this.controller.abort(new Error('Recording stopping'));}
 stop(){if(this.result)return Promise.resolve(this.result);if(this.stopping)return this.stopping;const stop=this.finish();this.stopping=stop;void stop.finally(()=>{this.stopping=undefined;}).catch(()=>{});return stop;}
 private async finish():Promise<RecordingResult>{
  this.quiesce();await this.pump;
  if(this.encoder&&!this.encoderFinalized){
   if(this.frame&&!this.failure)try{await this.write(this.frame,true);}catch(error){this.failure??=error;}
   this.encoder.child.stdin?.end();
   if(!await this.encoder.wait(15000)){this.failure??=new Error('Video encoder did not finalize');await this.encoder.stop();}
   if(this.encoder.child.exitCode!==0)this.failure??=new Error('Video encoding failed: '+this.stderr);
   await this.encoder.stop();
   this.encoderFinalized=true;
  }
  if(!this.sourceClosed){await this.source?.close();this.sourceClosed=true;}await this.journal?.close();this.journal=undefined;
  if(!this.evidence){
   const artifacts:string[]=[];for(const extension of ['.mp4','.frames.jsonl'])try{if((await stat(this.sink.file(this.prefix+extension))).size>32)artifacts.push(this.prefix+extension);}catch{}
   const quality={...this.source?.quality?.(),deliveredFrames:this.frames,skippedFrames:this.skippedFrames,lastSequence:this.frame?.sequence};
   const complete=!this.failure&&!quality.skippedFrames&&this.frames>1&&artifacts.includes(this.prefix+'.mp4');
   const result:RecordingResult={artifacts,completeness:complete?'complete':'partial',source:this.source?.source??'unavailable',mode:this.source?.mode??'snapshot',quality,...(!complete?{reason:this.failure instanceof Error?this.failure.message:quality.skippedFrames?'Recording consumer skipped '+quality.skippedFrames+' source frames':'Recording did not receive enough frames'}:{})};
   this.evidence={result,name:path.basename(this.prefix)+'.json',contents:JSON.stringify({...result,frames:this.frames,startedAt:this.startedAt?new Date(this.startedAt).toISOString():null,stoppedAt:new Date().toISOString(),clock:'host-receipt',audio:false,terminalFrame:'last captured frame held until stop'})};
  }
  // An immutable artifact may already exist when the following event write fails.
  // Keep each acknowledged finalization step; a retry must only write missing evidence.
  const evidence=this.evidence;
  if(!evidence.blob){evidence.blob=await this.sink.blob(this.runId,evidence.name,evidence.contents);evidence.result.artifacts.push(evidence.blob);}
  await this.sink.event(this.runId,'video_coverage',evidence.result);this.result=evidence.result;return this.result;
 }
}
