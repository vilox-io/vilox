import {simulatorPreview} from './preview.js';
import {spawn,execFile,type ChildProcess} from 'node:child_process';
import {promisify} from 'node:util';
import {stat,chmod} from 'node:fs/promises';
import type {CaptureSink} from './contracts.js';
import {id} from './identity.js';
const exec=promisify(execFile);
interface PreviewFrame {image:Buffer;at:string;mime:string;epoch:number}
const hubs=new Map<string,{runId:string;frame?:Buffer;at?:string;mime?:string;epoch:number;frames:PreviewFrame[]}>();
export function videoFrameWindow(deviceId:string,runId:string,start:number,end:number){
 const hub=hubs.get(deviceId);if(!hub||hub.runId!==runId)return{available:false,reason:'没有属于本次执行的视频源'};
 return selectVideoWindow(hub.frames,start,end);
}
export function selectVideoWindow(history:PreviewFrame[],start:number,end:number){
 const frames=history.filter(f=>Date.parse(f.at)>=start-500&&Date.parse(f.at)<=end+500);
 if(frames.length<2||Date.parse(frames[0]!.at)>start+500||Date.parse(frames.at(-1)!.at)<end)return{available:false,reason:'历史画面没有覆盖所需时间窗口'};
 if(new Set(frames.map(f=>f.epoch)).size!==1)return{available:false,reason:'观察窗口跨越录制中断，不能作连续时序判断'};
 const gaps=frames.slice(1).map((f,i)=>Date.parse(f.at)-Date.parse(frames[i]!.at));const maxGapMs=Math.max(...gaps);
 if(maxGapMs>1000)return{available:false,reason:'帧间隔超过一秒，时序证据不足',maxGapMs};
 const stride=Math.max(1,Math.ceil(frames.length/30)),selected=frames.filter((_,i)=>i%stride===0);if(selected.at(-1)!==frames.at(-1))selected.push(frames.at(-1)!);
 const sampleGapMs=Math.max(...selected.slice(1).map((f,i)=>Date.parse(f.at)-Date.parse(selected[i]!.at)));
 if(sampleGapMs>1000)return{available:false,reason:'所需窗口超过当前精细采样预算，请使用明确的分段检查',maxGapMs:sampleGapMs};
 return{available:true,frames:selected,maxGapMs:sampleGapMs,timestampSource:'host-receive',start,end};
}
export function videoPreview(deviceId:string,runId:string){const hub=hubs.get(deviceId);if(!hub||hub.runId!==runId||!hub.frame)return{available:false};return{available:true,image:hub.frame.toString('base64'),at:hub.at,epoch:hub.epoch,mime:hub.mime??'image/jpeg'};}
export async function devicePreview(deviceId:string,runId:string){const frame=videoPreview(deviceId,runId);return frame.available?frame:simulatorPreview(deviceId,runId);}
export async function startVideoHub(adb:string,serial:string,sink:CaptureSink,runId:string){
 const ffmpeg=process.env.MTEST_FFMPEG_PATH??'ffmpeg';
 try{await exec(ffmpeg,['-version'],{timeout:3000,maxBuffer:64000});}catch{return undefined;}
 if(hubs.has(serial))throw new Error('Device capture already owned');
 const hub:{runId:string;frame?:Buffer;at?:string;mime?:string;epoch:number;frames:PreviewFrame[]}={runId,epoch:0,frames:[]};hubs.set(serial,hub);
 const remember=()=>{if(!hub.frame||!hub.at)return;const now=Date.parse(hub.at),last=hub.frames.at(-1);if(last&&now-Date.parse(last.at)<200)return;hub.frames.push({image:hub.frame,at:hub.at,mime:hub.mime??'image/jpeg',epoch:hub.epoch});while(hub.frames.length&&now-Date.parse(hub.frames[0]!.at)>120000)hub.frames.shift();};
 let stopped=false,source:ChildProcess|undefined,encoder:ChildProcess|undefined,remotePid='';
 const files:string[]=[];
 // Seed a still preview once; subsequent frames share the recording decoder.
 try{const initial=await exec(adb,['-s',serial,'exec-out','screencap','-p'],{encoding:'buffer',timeout:3000,maxBuffer:16*1024*1024});hub.frame=initial.stdout;hub.mime='image/png';hub.at=new Date().toISOString();remember();}catch{}
 const loop=(async()=>{
  while(!stopped){
   hub.epoch++;if(hub.epoch>1){hub.frame=undefined;hub.at=undefined;}const relative=`runs/${runId}/${id('video')}.mp4`,filename=sink.file(relative),began=Date.now();remotePid='';
   encoder=spawn(ffmpeg,['-hide_banner','-loglevel','error','-y','-probesize','32','-analyzeduration','0','-use_wallclock_as_timestamps','1','-threads','1','-f','h264','-i','pipe:0','-map','0:v','-c:v','copy','-movflags','+frag_keyframe+empty_moov',filename,'-map','0:v','-vf','scale=480:-2','-c:v','mjpeg','-f','image2pipe','pipe:1'],{stdio:['pipe','pipe','pipe']});
   // The PID belongs to this recording only; never kill another screenrecord process.
   source=spawn(adb,['-s',serial,'exec-out','sh','-c','screenrecord --output-format=h264 --bit-rate 2000000 --time-limit 180 - & p=$!; echo MTEST_VIDEO_PID=$p >&2; wait $p'],{stdio:['ignore','pipe','pipe']});
   let error='',jpeg=Buffer.alloc(0);let stderr='';
   encoder.on('error',e=>{error+=e.message;source?.kill('SIGTERM')});source.on('error',e=>{error+=e.message;encoder?.stdin?.end()});
   encoder.stdin?.on('error',e=>{if(!stopped)error+=e.message;source?.kill('SIGTERM')});
   source.stderr?.on('data',chunk=>{stderr=(stderr+chunk.toString()).slice(-1000);remotePid=/MTEST_VIDEO_PID=(\d+)/.exec(stderr)?.[1]??remotePid;});
   let header=Buffer.alloc(0),headerDone=false;const input=encoder.stdin!;
   source.stdout?.on('data',chunk=>{if(!headerDone){header=Buffer.concat([header,chunk]);const newline=header.indexOf(10);if(newline<0){if(header.length>256)source?.kill('SIGTERM');return;}const marker=/^MTEST_VIDEO_PID=(\d+)$/.exec(header.subarray(0,newline).toString());if(!marker){error+='Missing recording identity';source?.kill('SIGTERM');return;}remotePid=marker[1]!;chunk=header.subarray(newline+1);headerDone=true;}if(!input.write(chunk))source?.stdout?.pause()});input.on('drain',()=>source?.stdout?.resume());source.once('close',()=>input.end());encoder.stderr?.on('data',chunk=>{error=(error+chunk.toString()).slice(-1500)});
   encoder.stdout?.on('data',chunk=>{jpeg=Buffer.concat([jpeg,chunk]);if(jpeg.length>8*1024*1024){jpeg=Buffer.alloc(0);return;}let end;while((end=jpeg.indexOf(Buffer.from([255,217])))>=0){const image=jpeg.subarray(0,end+2);jpeg=jpeg.subarray(end+2);if(image[0]===255&&image[1]===216){hub.frame=Buffer.from(image);hub.mime='image/jpeg';hub.at=new Date().toISOString();remember();}}});
   const completed=await new Promise<number|null>(resolve=>{encoder!.once('close',resolve)});
   if(source.exitCode===null){if(remotePid)await exec(adb,['-s',serial,'shell','kill','-INT',remotePid],{timeout:2000}).catch(()=>{});source.kill('SIGTERM');}
   const durationMs=Date.now()-began;
   try{const size=(await stat(filename)).size;if(size<32)throw Error('empty video');await chmod(filename,0o600);files.push(relative);await sink.event(runId,'video_coverage',{path:relative,bytes:size,durationMs,epoch:hub.epoch,completeWindow:stopped&&completed===0,segmented:true});}catch(e){error+=String(e)}
   if(error||completed!==0)await sink.event(runId,'capture_warning',{evidenceMissing:'video_segment',message:error||'Encoder stopped',epoch:hub.epoch});
   if(!stopped){await sink.event(runId,'video_gap',{at:new Date().toISOString(),reason:durationMs>175000?'platform segment limit':'source ended',epoch:hub.epoch});if(durationMs<5000)break;}
  }
 })();
 // Observe rejection immediately so a failed evidence sink cannot leak an unhandled task.
 const settled=loop.then(()=>({error:undefined as unknown}),error=>({error}));
 const stop=async()=>{
  stopped=true;
  if(remotePid)await exec(adb,['-s',serial,'shell','kill','-INT',remotePid],{timeout:2000}).catch(()=>{});
  else source?.kill('SIGTERM');
  const timer=setTimeout(()=>{source?.kill('SIGTERM');encoder?.kill('SIGKILL')},5000);
  try{const result=await settled;if(result.error)throw result.error;return files;}finally{clearTimeout(timer);if(hubs.get(serial)===hub)hubs.delete(serial);}
 };
 try{await sink.event(runId,'capture_started',{source:'shared-h264',previewSampling:'latest-frame',timestampSource:'host-receive',recordingLimitSeconds:180,segmented:true});}catch(error){await stop().catch(()=>{});throw error;}
 return stop;
}
