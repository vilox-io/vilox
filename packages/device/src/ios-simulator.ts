import {registerPreview} from './preview.js';
import {spawn,execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,mkdtemp,readFile,rm,stat} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import type {CaptureSink} from './contracts.js';
import {id} from './identity.js';

const exec=promisify(execFile);
const sleep=(ms:number)=>new Promise(resolve=>setTimeout(resolve,ms));

export async function iosSimulatorAppInstalled(deviceId:string,bundleId:string){
  if(!/^[A-Za-z0-9.-]+$/.test(bundleId))throw new Error('iOS Bundle ID 无效');
  try{await exec('xcrun',['simctl','get_app_container',deviceId,bundleId,'app'],{timeout:15000,maxBuffer:4*1024*1024});return true;}
  catch{return false;}
}

/** Simulator-only media capture; all UI control goes through IosDriver/WDA. */
export async function startIosSimulatorCapture(deviceId:string,store:CaptureSink,runId:string){
  const relative=`runs/${runId}/${id('recording')}.mp4`,local=store.file(relative);
  await mkdir(path.dirname(local),{recursive:true,mode:0o700});
  const previewFolder=await mkdtemp(path.join(os.tmpdir(),'vela-preview-')),previewFile=path.join(previewFolder,'frame.jpg');
  let unregister:()=>Promise<void>;
  try{
    unregister=registerPreview(deviceId,runId,async()=>{
      try{await exec('xcrun',['simctl','io',deviceId,'screenshot','--type=jpeg',previewFile],{timeout:5000,maxBuffer:64000});return await readFile(previewFile);}
      finally{await rm(previewFile,{force:true});}
    });
  }catch(error){await rm(previewFolder,{recursive:true,force:true});throw error;}
  const video=spawn('xcrun',['simctl','io',deviceId,'recordVideo','--codec=h264','--force',local],{stdio:['ignore','ignore','pipe']});
  let error='';video.on('error',e=>{error=e.message});video.stderr?.on('data',chunk=>{error=(error+chunk.toString()).slice(-1000);});
  try{await store.event(runId,'capture_started',{source:'simctl',recordingLimitSeconds:null});}
  catch(cause){await unregister();await rm(previewFolder,{recursive:true,force:true});video.kill('SIGTERM');throw cause;}
  return async()=>{
    await unregister();await rm(previewFolder,{recursive:true,force:true});
    if(video.exitCode===null)video.kill('SIGINT');
    if(video.exitCode===null)await Promise.race([new Promise<void>(resolve=>video.once('exit',()=>resolve())),sleep(5000)]);
    if(video.exitCode===null&&video.signalCode===null){video.kill('SIGKILL');await store.event(runId,'capture_warning',{message:'Recording did not close within deadline',evidenceMissing:'video_end'});return[];}
    try{const size=(await stat(local)).size;if(size<32)throw new Error('empty recording');await store.event(runId,'video_coverage',{path:relative,bytes:size});return[relative];}
    catch(cause){await store.event(runId,'capture_warning',{message:error||String(cause),evidenceMissing:'video'});return[];}
  };
}
