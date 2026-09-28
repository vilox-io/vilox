/** On-demand simulator preview. Multiple viewers share one bounded in-flight capture. */
const sources=new Map<string,{runId:string;read:()=>Promise<Buffer>;pending?:Promise<unknown>;frame?:Buffer;at?:number}>();
export function registerPreview(deviceId:string,runId:string,read:()=>Promise<Buffer>){
 if(sources.has(deviceId))throw new Error('Preview already owned');const source={runId,read};sources.set(deviceId,source);
 return async()=>{if(sources.get(deviceId)===source)sources.delete(deviceId);await (source as {pending?:Promise<unknown>}).pending?.catch(()=>{});};
}
export async function simulatorPreview(deviceId:string,runId:string){
 const source=sources.get(deviceId);if(!source||source.runId!==runId)return{available:false};
 const result=()=>sources.get(deviceId)===source&&source.frame?{available:true,image:source.frame.toString('base64'),mime:'image/jpeg',at:new Date(source.at!).toISOString(),source:'on-demand-simulator',sharedWithRecording:false}:{available:false};
 if(source.frame&&Date.now()-source.at!<1000)return result();
 if(!source.pending)source.pending=(async()=>{const frame=await source.read();if(frame.length>16*1024*1024||frame[0]!==255||frame[1]!==216)throw Error('Invalid preview frame');source.frame=frame;source.at=Date.now();})().finally(()=>{source.pending=undefined});
 await source.pending;return result();
}
