import {spawn,execFile,type ChildProcess} from 'node:child_process';
import {promisify} from 'node:util';
import {stat,chmod,mkdir} from 'node:fs/promises';
import path from 'node:path';
import type {CaptureSink} from './contracts.js';
import {id} from './identity.js';

const exec=promisify(execFile);
const captures=new Set<string>();

/** Segmented Android recording. UI observations and screenshots remain separate evidence. */
export async function startVideoHub(adb:string,serial:string,sink:CaptureSink,runId:string){
 const ffmpeg=process.env.VELA_FFMPEG_PATH??'ffmpeg';
 try{await exec(ffmpeg,['-version'],{timeout:3000,maxBuffer:64000});}catch{return undefined;}
 if(captures.has(serial))throw new Error('Device capture already owned');
 captures.add(serial);
 let stopped=false,source:ChildProcess|undefined,encoder:ChildProcess|undefined,remotePid='';
 const files:string[]=[];
 const loop=(async()=>{
  while(!stopped){
   const relative=`artifacts/${runId}/${id('video')}.mp4`,filename=sink.file(relative),began=Date.now();remotePid='';
   await mkdir(path.dirname(filename),{recursive:true,mode:0o700});
   encoder=spawn(ffmpeg,['-hide_banner','-loglevel','error','-y','-probesize','32','-analyzeduration','0','-f','h264','-i','pipe:0','-map','0:v','-c:v','copy','-movflags','+frag_keyframe+empty_moov',filename],{stdio:['pipe','ignore','pipe']});
   source=spawn(adb,['-s',serial,'exec-out','sh','-c','screenrecord --output-format=h264 --bit-rate 2000000 --time-limit 180 - & p=$!; echo VELA_VIDEO_PID=$p >&2; wait $p'],{stdio:['ignore','pipe','pipe']});
   let error='',stderr='';
   encoder.on('error',event=>{error+=event.message;source?.kill('SIGTERM')});
   source.on('error',event=>{error+=event.message;encoder?.stdin?.end()});
   encoder.stdin?.on('error',event=>{if(!stopped)error+=event.message;source?.kill('SIGTERM')});
   source.stderr?.on('data',chunk=>{stderr=(stderr+chunk.toString()).slice(-1000);remotePid=/VELA_VIDEO_PID=(\d+)/.exec(stderr)?.[1]??remotePid;});
   source.stdout?.pipe(encoder.stdin!);
   encoder.stderr?.on('data',chunk=>{error=(error+chunk.toString()).slice(-1500)});
   const completed=await new Promise<number|null>(resolve=>encoder!.once('close',resolve));
   if(source.exitCode===null){if(remotePid)await exec(adb,['-s',serial,'shell','kill','-INT',remotePid],{timeout:2000}).catch(()=>{});source.kill('SIGTERM');}
   const durationMs=Date.now()-began;
   try{const size=(await stat(filename)).size;if(size<32)throw Error('empty video');await chmod(filename,0o600);files.push(relative);await sink.event(runId,'video_coverage',{path:relative,bytes:size,durationMs,completeWindow:stopped&&completed===0,segmented:true});}catch(cause){error+=String(cause);}
   if(error||completed!==0)await sink.event(runId,'capture_warning',{evidenceMissing:'video_segment',message:error||'Encoder stopped'});
   if(!stopped){await sink.event(runId,'video_gap',{at:new Date().toISOString(),reason:durationMs>175000?'platform segment limit':'source ended'});if(durationMs<5000)break;}
  }
 })();
 const settled=loop.then(()=>({error:undefined as unknown}),error=>({error}));
 const stop=async()=>{
  stopped=true;
  if(remotePid)await exec(adb,['-s',serial,'shell','kill','-INT',remotePid],{timeout:2000}).catch(()=>{});else source?.kill('SIGTERM');
  const timer=setTimeout(()=>{source?.kill('SIGTERM');encoder?.kill('SIGKILL')},5000);
  try{const result=await settled;if(result.error)throw result.error;return files;}finally{clearTimeout(timer);captures.delete(serial);}
 };
 try{await sink.event(runId,'capture_started',{source:'segmented-h264',recordingLimitSeconds:180,segmented:true});}catch(error){await stop().catch(()=>{});throw error;}
 return stop;
}
