import {createServer,type Socket} from 'node:net';import {finished} from 'node:stream/promises';import {z} from 'zod';
import {AppFileOwnershipError,type AppFileInputProducer} from './app-files.js';
import {strictAppFileJson} from './app-file-mutations.js';

export const HarmonyUploadForward=z.object({local:z.number().int().min(1).max(65535),remote:z.number().int().min(1).max(65535)}).strict();
export type HarmonyUploadForward=z.infer<typeof HarmonyUploadForward>;
export function harmonyForwardInventory(text:string){
 if(text.trim()==='[Empty]')return[];
 return text.trim().split('\n').map(line=>{const m=/^(\S+)\s+(\S+)\s+(\S+)\s+\[(Forward|Reverse)\]$/.exec(line.trim());if(!m)throw new AppFileOwnershipError('HDC forward inventory is not attributable');return{deviceId:m[1]!,from:m[2]!,to:m[3]!,direction:m[4]!};});
}

/** HDC noninteractive shell does not carry stdin. A single authenticated
 * loopback connection carries the same bounded source after native admission.
 * The adapter durably owns and verifies the exact reverse-forward pair. */
export async function harmonyUploadInput(transferId:string,source:AppFileInputProducer,expected?:{owner:string;uid:number;sourceId:string;parentIdentity:string;rootIdentity:string}){
 if(!/^[a-f0-9]{32}$/.test(transferId))throw Error('Invalid native upload identity');
 const sockets=new Set<Socket>();let accepted:Socket|undefined,nativePid:number|undefined,resolve!:(socket:Socket)=>void,reject!:(error:Error)=>void;
 const connection=new Promise<Socket>((yes,no)=>{resolve=yes;reject=no;});void connection.catch(()=>{});
 const server=createServer(socket=>{
  sockets.add(socket);socket.once('close',()=>sockets.delete(socket));socket.on('error',()=>{});let header=Buffer.alloc(0);
  const data=(part:Buffer)=>{header=Buffer.concat([header,part]);const end=header.indexOf(10);try{if(header.length>8192||accepted||end>=0&&end!==header.length-1)throw Error('input handshake framing');if(end<0)return;
   const identity=z.string().regex(/^\d+:\d+:\d+$/),value=z.object({protocol:z.literal(1),operation:z.literal('push-stream'),owner:z.string(),uid:z.number().int().nonnegative(),pid:z.number().int().positive(),transferId:z.literal(transferId),sourceId:z.string(),parentIdentity:identity,rootIdentity:identity}).strict().parse(strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(header.subarray(0,end))));
   if(expected&&Object.entries(expected).some(([key,valueExpected])=>(value as any)[key]!==valueExpected))throw Error('input handshake ownership');nativePid=value.pid;socket.off('data',data);socket.pause();accepted=socket;resolve(socket);
  }catch{socket.destroy();reject(new AppFileOwnershipError('Upload connection belongs to another transfer/resource'));}};socket.on('data',data);
 });
 await new Promise<void>((yes,no)=>{server.once('error',no);server.listen(0,'127.0.0.1',()=>{server.off('error',no);yes();});});
 server.on('error',error=>reject(new AppFileOwnershipError(String(error))));const address=server.address();if(!address||typeof address==='string')throw Error('No private upload listener');
 return{localPort:address.port,get nativePid(){return nativePid;},produce:async(_stdin:NodeJS.WritableStream,pid:number|undefined,signal:AbortSignal)=>{
  const abort=()=>{reject(new AppFileOwnershipError('Upload connection cancelled'));for(const socket of sockets)socket.destroy();};signal.addEventListener('abort',abort,{once:true});try{signal.throwIfAborted();const socket=await connection;signal.throwIfAborted();await source(socket,pid,signal);socket.end();await finished(socket,{readable:false,cleanup:true});signal.throwIfAborted();}finally{signal.removeEventListener('abort',abort);}
 },close:async()=>{reject(new AppFileOwnershipError('Upload listener ended'));const closed=[...sockets].map(socket=>new Promise<void>(yes=>{if(socket.closed)yes();else{socket.once('close',yes);socket.destroy();}}));await Promise.all(closed);await new Promise<void>((yes,no)=>server.close(e=>e?no(e):yes()));}};
}
