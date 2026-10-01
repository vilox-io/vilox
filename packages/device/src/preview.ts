/** On-demand preview. Viewers share a bounded capture; it is not continuous video evidence. */
interface PreviewSource {runId:string;read:()=>Promise<Buffer>;mime:'image/jpeg'|'image/png';source:string;closing:boolean;pending?:Promise<void>;frame?:Buffer;at?:number}
const sources=new Map<string,PreviewSource>();
export function registerPreview(deviceId:string,runId:string,read:()=>Promise<Buffer>,options:{mime:'image/jpeg'|'image/png';source:string}={mime:'image/jpeg',source:'ios-simulator'}){
 if(sources.has(deviceId))throw new Error('Preview already owned');
 const source:PreviewSource={runId,read,...options,closing:false};sources.set(deviceId,source);
 return async()=>{
  source.closing=true;
  await source.pending?.catch(()=>{});
  if(sources.get(deviceId)===source)sources.delete(deviceId);
 };
}
export async function sharedPreview(deviceId:string,runId:string){
 const source=sources.get(deviceId);if(!source||source.runId!==runId||source.closing)return{available:false};
 const result=()=>sources.get(deviceId)===source&&!source.closing&&source.frame?{available:true,image:source.frame.toString('base64'),mime:source.mime,at:new Date(source.at!).toISOString(),source:source.source,mode:'on-demand',timestampSource:'host-receive',sharedWithRecording:false}:{available:false};
 if(source.frame&&Date.now()-source.at!<1000)return result();
 if(!source.pending)source.pending=(async()=>{
  const frame=await source.read();
  const valid=source.mime==='image/png'
   ? frame.length>=33&&frame.subarray(0,8).toString('hex')==='89504e470d0a1a0a'&&frame.toString('ascii',12,16)==='IHDR'&&frame.readUInt32BE(16)>0&&frame.readUInt32BE(20)>0
   : frame.length>=4&&frame[0]===255&&frame[1]===216&&frame.at(-2)===255&&frame.at(-1)===217;
  if(frame.length>16*1024*1024||!valid)throw Error('Invalid preview frame');
  source.frame=frame;source.at=Date.now();
 })().finally(()=>{source.pending=undefined});
 try{await source.pending;return result();}
 catch(error){source.frame=undefined;source.at=undefined;return{available:false,reason:String(error),source:source.source};}
}
