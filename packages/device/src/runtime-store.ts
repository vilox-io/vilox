import {mkdir,open,readFile,readdir,rename,writeFile,realpath,stat} from 'node:fs/promises';
import path from 'node:path';
import {id,bytesHash} from './identity.js';
import type {DeviceSessionInfo,OperationReceipt} from './runtime-contract.js';

/** Device journals contain no test business rules and can be read without a live daemon. */
export class DeviceJournal {
  readonly root:string;
  constructor(root:string){this.root=path.resolve(root);}
  async canonicalRoot(){await this.init();return realpath(this.root);}
  file(...parts:string[]){
    const target=path.resolve(this.root,...parts);
    if(!target.startsWith(path.resolve(this.root)+path.sep))throw Error('Device artifact path outside runtime');
    return target;
  }
  private safe(value:string){if(!/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/.test(value))throw Error('Invalid device artifact identity');return value;}
  async init(){await mkdir(this.root,{recursive:true,mode:0o700});}
  async write(relative:string,value:unknown){
    const file=this.file(relative);await mkdir(path.dirname(file),{recursive:true,mode:0o700});
    const temp=file+'.'+id('write')+'.tmp';await writeFile(temp,JSON.stringify(value,null,2),{mode:0o600});await rename(temp,file);
  }
  async session(value:DeviceSessionInfo){await this.write(`sessions/${this.safe(value.id)}.json`,value);}
  async sessions():Promise<DeviceSessionInfo[]>{
    let names:string[];try{names=await readdir(this.file('sessions'));}catch(e:any){if(e.code==='ENOENT')return[];throw e;}
    return Promise.all(names.filter(n=>n.endsWith('.json')).map(async name=>JSON.parse(await readFile(this.file('sessions',name),'utf8'))));
  }
  async operation(receipt:OperationReceipt){await this.write(`operations/${this.safe(receipt.sessionId)}/${this.safe(receipt.id)}.json`,receipt);}
  async receipt(sessionId:string,requestId:string):Promise<OperationReceipt|undefined>{
    try{return JSON.parse(await readFile(this.file('operations',this.safe(sessionId),this.safe(requestId)+'.json'),'utf8'));}
    catch(e:any){if(e.code==='ENOENT')return;throw e;}
  }
  async operations(sessionId:string):Promise<OperationReceipt[]>{
    const directory=this.file('operations',this.safe(sessionId));let names:string[];
    try{names=await readdir(directory);}catch(e:any){if(e.code==='ENOENT')return[];throw e;}
    const rows=await Promise.all(names.filter(n=>n.endsWith('.json')).map(async name=>JSON.parse(await readFile(path.join(directory,name),'utf8'))));
    return rows.sort((a,b)=>a.startedAt.localeCompare(b.startedAt));
  }
  async blob(sessionId:string,name:string,bytes:Uint8Array|string){
    const relative=`evidence/${this.safe(sessionId)}/${this.safe(name)}`;const file=this.file(relative);await mkdir(path.dirname(file),{recursive:true,mode:0o700});
    const handle=await open(file,'wx',0o600);try{await handle.writeFile(bytes);}finally{await handle.close();}return relative;
  }
  async image(sessionId:string,snapshotId:string){
    const directory=this.file('evidence',this.safe(sessionId));
    const metadata=JSON.parse(await readFile(path.join(directory,this.safe(snapshotId)+'.json'),'utf8'));
    if(metadata.sessionId!==sessionId||metadata.id!==snapshotId||!metadata.screenshot)throw Error('该观察没有截图证据');
    const expected=`evidence/${sessionId}/${snapshotId}.png`;
    if(metadata.screenshot.path!==expected)throw Error('截图路径不属于该观察');
    const file=await realpath(this.file(expected)),root=await realpath(directory);
    if(!file.startsWith(root+path.sep))throw Error('截图越过会话证据范围');
    if((await stat(file)).size>8*1024*1024)throw Error('截图超过图像工具预算，请使用本地原始证据');
    const bytes=await readFile(file);if(bytesHash(bytes)!==metadata.screenshot.sha256)throw Error('截图证据已改变');
    return{mimeType:'image/png',data:bytes.toString('base64'),snapshotId,sha256:metadata.screenshot.sha256,coordinates:{screenWidth:metadata.width,screenHeight:metadata.height,imageWidth:metadata.screenshot.width,imageHeight:metadata.screenshot.height,actionSpace:'normalized-0-to-1'}};
  }
}
