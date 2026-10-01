import {operationInputs} from './operations.js';
import net from 'node:net';
import path from 'node:path';
import {spawn} from 'node:child_process';
import {fileURLToPath} from 'node:url';
import {deviceSocketPath} from './daemon.js';
import {id} from './identity.js';
import {RpcResponse,rpcVersion} from './wire.js';
import {runtimeProtocolVersion,DeviceRuntimeError} from './runtime-contract.js';

/** Persistent client; transport errors never cause an automatic action replay. */
export class DeviceClient {
  private socket?:net.Socket;private connecting?:Promise<void>;private buffer='';
  private pending=new Map<string,{resolve:(value:any)=>void;reject:(error:Error)=>void;timer:ReturnType<typeof setTimeout>}>();
  constructor(readonly root:string){}
  get connected(){return !!this.socket&&!this.socket.destroyed&&!this.connecting;}
  async connect(){
    if(this.connecting)return this.connecting;
    if(this.socket&&!this.socket.destroyed)return;
    const connection=new Promise<void>((resolve,reject)=>{
      const socket=net.createConnection(deviceSocketPath(this.root));this.socket=socket;
      socket.setTimeout(2500,()=>socket.destroy(new DeviceRuntimeError('CONNECT_TIMEOUT','连接设备运行时超时，未发送操作')));
      socket.setEncoding('utf8');socket.once('connect',()=>{socket.setTimeout(0);resolve();});socket.once('error',reject);
      socket.on('error',error=>{if(this.socket===socket)this.fail(new DeviceRuntimeError('TRANSPORT_CLOSED','设备运行时连接失败；未自动重发请求：'+error.message))});socket.on('close',()=>{if(this.socket===socket)this.fail(new DeviceRuntimeError('TRANSPORT_CLOSED','设备运行时连接关闭；未自动重发请求'))});
      socket.on('data',(chunk:string)=>{
        if(this.socket!==socket)return;
        this.buffer+=chunk;if(Buffer.byteLength(this.buffer)>16*1024*1024){this.fail(new DeviceRuntimeError('PROTOCOL_ERROR','Device response exceeds 16 MB'));socket.destroy();return;}
        let end:number;while((end=this.buffer.indexOf('\n'))>=0){const line=this.buffer.slice(0,end);this.buffer=this.buffer.slice(end+1);
          try{const response=RpcResponse.parse(JSON.parse(line)),request=this.pending.get(String(response.id));if(!request)continue;this.pending.delete(String(response.id));clearTimeout(request.timer);
            if('error' in response)request.reject(new DeviceRuntimeError(response.error.data?.code??'RPC_'+response.error.code,response.error.message,response.error.data?.dispatched===true,response.error.code));else request.resolve(response.result);
          }catch(error){this.fail(new DeviceRuntimeError('PROTOCOL_ERROR','Invalid JSON-RPC response; no automatic action replay'));socket.destroy();}
        }
      });
    });
    const ready=connection.then(async()=>{const info=await this.send<{protocolVersion:number}|null>('info',{},1500);if(!info||info.protocolVersion!==runtimeProtocolVersion)throw new DeviceRuntimeError('PROTOCOL_MISMATCH','Device API version mismatch; no device operation was sent');});
    this.connecting=ready;
    try{await ready;}catch(error){this.socket?.destroy();this.fail(error as Error);throw error;}finally{this.connecting=undefined;}
  }
  private fail(error:Error){for(const p of this.pending.values()){clearTimeout(p.timer);p.reject(error);}this.pending.clear();this.buffer='';}
  async call<T=any>(method:string,params:Record<string,unknown>={},timeoutMs?:number):Promise<T>{
    const pullBudget=method==='files_pull'?operationInputs.files_pull.parse(params.input).request.timeoutMs:method==='files_push'?operationInputs.files_push.parse(params.input).request.timeoutMs:undefined;
    const timeout=timeoutMs??(pullBudget===undefined?150000:pullBudget+150000);
    await this.connect();return this.send<T>(method,params,timeout);
  }
  private send<T>(method:string,params:Record<string,unknown>,timeoutMs:number):Promise<T>{
    const requestId=id('rpc');
    return new Promise<T>((resolve,reject)=>{
      const timer=setTimeout(()=>{this.pending.delete(requestId);reject(new DeviceRuntimeError('TRANSPORT_TIMEOUT','等待设备运行时超时；读取请求回执确认结果，不能自动重复动作'));},timeoutMs);
      this.pending.set(requestId,{resolve,reject,timer});
      this.socket!.write(JSON.stringify({jsonrpc:rpcVersion,id:requestId,method,params})+'\n',error=>{if(error){clearTimeout(timer);this.pending.delete(requestId);reject(new DeviceRuntimeError('TRANSPORT_CLOSED','设备请求发送结果未确认；未自动重发：'+error.message));}});
    });
  }
  close(){this.socket?.destroy();this.socket=undefined;this.fail(new DeviceRuntimeError('CLIENT_CLOSED','设备客户端已关闭'));}
}

export async function connectDeviceRuntime(root:string,autoStart=true):Promise<DeviceClient>{
  const client=new DeviceClient(root);
  try{await client.connect();return client;}
  catch(error:any){client.close();if(!autoStart||!['ENOENT','ECONNREFUSED'].includes(error.code))throw error;}
  const entry=path.join(path.dirname(fileURLToPath(import.meta.url)),'device-cli.js');
  const processHandle=spawn(process.execPath,[entry,'daemon','start','--home',root],{detached:true,stdio:'ignore',env:{...process.env,ELECTRON_RUN_AS_NODE:'1'}});processHandle.unref();
  let spawnError:Error|undefined;processHandle.on('error',e=>{spawnError=e;});
  const deadline=Date.now()+10000;
  while(Date.now()<deadline){
    if(spawnError)throw spawnError;
    const candidate=new DeviceClient(root);
    try{await candidate.connect();return candidate;}
    catch(error:any){candidate.close();if(!['ENOENT','ECONNREFUSED'].includes(error.code))throw error;}
    await new Promise(resolve=>setTimeout(resolve,100));
  }
  throw new DeviceRuntimeError('STARTUP_TIMEOUT','设备运行时未在启动预算内就绪；请运行 vela device daemon start 查看启动原因');
}
