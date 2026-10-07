import {request as httpRequest} from 'node:http';
import {request as httpsRequest} from 'node:https';
import type {WorkspaceConnection} from './workspace-connection.js';
import {createHash} from 'node:crypto';

export interface RemoteWorkspaceOptions {url:string;tokenEnv:string}

/** Trusted DeviceHost: execution, pooling and cleanup remain in the owning Service. */
export async function connectRemoteWorkspace(options:RemoteWorkspaceOptions):Promise<WorkspaceConnection>{
  const url=new URL(options.url),loopback=['127.0.0.1','localhost','[::1]'].includes(url.hostname);
  if((url.protocol!=='https:'&&!(url.protocol==='http:'&&loopback))||url.username||url.password||url.pathname!=='/'||url.search||url.hash)throw new Error('DeviceHost requires a root HTTPS URL (HTTP is allowed only over loopback)');
  if(!/^[A-Za-z_][A-Za-z0-9_]*$/.test(options.tokenEnv))throw new Error('Invalid DeviceHost token environment variable');
  const token=process.env[options.tokenEnv];
  if(!token||token.length<32||token.length>512||!/^[\x21-\x7e]+$/.test(token))throw new Error('DeviceHost token environment variable is missing or invalid');
  let runtime:string|undefined,closed=false;
  const call=<T>(method:string,input:unknown={}):Promise<T>=>{
    if(closed)return Promise.reject(new Error('DeviceHost connection is closed'));
    return new Promise<T>((resolve,reject)=>{
      const data=JSON.stringify({method,input});
      const request=(url.protocol==='https:'?httpsRequest:httpRequest)(new URL('/api/call',url),{
        method:'POST',headers:{Authorization:`Bearer ${token}`,'Content-Type':'application/json','Content-Length':Buffer.byteLength(data),...(runtime?{'X-Vela-Runtime':runtime}:{})},
        signal:AbortSignal.timeout(method==='service.info'?10000:86_700_000),
      },async response=>{
        try{
          const chunks:Buffer[]=[];let bytes=0;
          for await(const chunk of response){bytes+=chunk.length;if(bytes>48*1024*1024){response.destroy();throw new Error('DeviceHost response exceeds the transport limit');}chunks.push(Buffer.from(chunk));}
          const value=JSON.parse(Buffer.concat(chunks).toString('utf8')),status=response.statusCode??0;
          if(status<200||status>=300)throw Object.assign(new Error(typeof value.error==='string'?value.error:`DeviceHost error ${status}`),{code:value.code,details:value.details});
          resolve(value as T);
        }catch(error){reject(error);}
      });
      // Connection loss is an unknown outcome. Never redirect or repeat a request.
      request.once('error',reject);request.end(data);
    });
  };
  const info=await call<{product?:{name?:string;apiVersion?:number};buildId?:string}>('service.info');
  if(info.product?.name!=='Vela'||info.product.apiVersion!==1||!info.buildId||! /^[a-f0-9]{64}$/.test(info.buildId))throw new Error('DeviceHost identity or protocol is invalid');
  runtime=info.buildId;
  const artifact=(relative:string,expected:{size:number;sha256:string})=>new Promise<Buffer>((resolve,reject)=>{
    if(closed){reject(new Error('DeviceHost connection is closed'));return;}
    if(!/^artifacts\/[A-Za-z0-9_.-]+\/(?:[A-Za-z0-9_.-]+\/)*[A-Za-z0-9_.-]+$/.test(relative)||!Number.isSafeInteger(expected.size)||expected.size<0||expected.size>512*1024*1024||! /^[a-f0-9]{64}$/.test(expected.sha256)){reject(new Error('Invalid DeviceHost artifact identity'));return;}
    const request=(url.protocol==='https:'?httpsRequest:httpRequest)(new URL('/artifact/'+relative,url),{headers:{Authorization:`Bearer ${token}`,'X-Vela-Runtime':runtime!},signal:AbortSignal.timeout(120000)},async response=>{
      try{
        if(response.statusCode!==200){response.resume();throw new Error(`DeviceHost artifact refused (${response.statusCode})`);}
        let size=0;const chunks:Buffer[]=[],hash=createHash('sha256');
        for await(const chunk of response){size+=chunk.length;if(size>expected.size){response.destroy();throw new Error('DeviceHost artifact size changed');}hash.update(chunk);chunks.push(Buffer.from(chunk));}
        if(size!==expected.size||hash.digest('hex')!==expected.sha256)throw new Error('DeviceHost artifact identity changed');resolve(Buffer.concat(chunks));
      }catch(error){reject(error);}
    });request.once('error',reject);request.end();
  });
  return{mode:'remote',url:url.origin,launchUrl:url.origin,call,artifact,close:async()=>{closed=true;}};
}
