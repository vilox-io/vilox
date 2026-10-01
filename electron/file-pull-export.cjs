const fs=require('node:fs/promises');
const {constants}=require('node:fs');
const path=require('node:path');
const {createHash}=require('node:crypto');
const identity=value=>`${value.uid}:${value.dev}:${value.ino}`;

// Only the main process receives a native-dialog destination. The HTTP API has no host path.
async function saveFilePull({backend,runId,outcome,destination,signal}){
  if(!backend||!/^http:\/\/127\.0\.0\.1:\d+$/.test(backend.url)||!/^[a-f0-9]{64}$/.test(backend.token))throw Error('Invalid local backend');
  const {AppFilePullOutcome}=await import('@vela/device/protocol');outcome=AppFilePullOutcome.parse(outcome);
  if(outcome.state!=='completed'||outcome.artifactRemovedAt)throw Error('没有保留的完整下载产物');
  if(!/^session_[a-f0-9]{16}$/.test(runId)||typeof destination!=='string'||!path.isAbsolute(destination))throw Error('Invalid export destination or run');
  const parent=await fs.realpath(path.dirname(destination)),target=path.join(parent,path.basename(destination)),directory=await fs.lstat(parent,{bigint:true});
  if(!directory.isDirectory()||directory.isSymbolicLink())throw Error('保存目录不可确认');
  try{await fs.lstat(target);throw Error('目标文件已存在，请选择新的文件名。');}catch(error){if(error.code!=='ENOENT')throw error;}
  signal?.throwIfAborted();const temporary=await fs.mkdtemp(path.join(parent,'.vela-export-'));
  const data=path.join(temporary,'data');let handle,admitted;
  try{
    await fs.chmod(temporary,0o700);handle=await fs.open(data,constants.O_CREAT|constants.O_EXCL|constants.O_RDWR|constants.O_NOFOLLOW,0o600);admitted=identity(await handle.stat({bigint:true}));
    const response=await fetch(backend.url+'/api/files/pull/export',{method:'POST',headers:{Authorization:'Bearer '+backend.token,'Content-Type':'application/json'},body:JSON.stringify({runId,transferId:outcome.request.transferId}),signal});
    if(!response.ok){const error=await response.json();throw Error(error.error||'完整文件导出失败');}
    if(response.headers.get('x-vela-transfer-id')!==outcome.request.transferId||response.headers.get('content-length')!==outcome.artifact.bytes||response.headers.get('x-vela-file-sha256')!==outcome.artifact.sha256||!response.body){await response.body?.cancel();throw Error('导出响应与原下载产物不符');}
    const expected=BigInt(outcome.artifact.bytes),hash=createHash('sha256');let total=0n;
    for await(const bytes of response.body){signal?.throwIfAborted();total+=BigInt(bytes.length);if(total>expected)throw Error('导出超过原下载大小');hash.update(bytes);await handle.writeFile(bytes);}
    if(total!==expected||hash.digest('hex')!==outcome.artifact.sha256)throw Error('导出大小或 SHA256 与原下载不符');
    await handle.sync();const before=await handle.stat({bigint:true});
    if(identity(before)!==admitted||before.size!==expected||before.nlink!==1n||(before.mode&0o077n)!==0n)throw Error('保存临时文件身份不符');
    const diskHash=createHash('sha256'),buffer=Buffer.alloc(65536);let offset=0n;
    while(offset<expected){signal?.throwIfAborted();const count=Number(expected-offset<65536n?expected-offset:65536n),read=await handle.read(buffer,0,count,offset);if(!read.bytesRead)throw Error('保存临时文件不完整');diskHash.update(buffer.subarray(0,read.bytesRead));offset+=BigInt(read.bytesRead);}
    const after=await handle.stat({bigint:true}),named=await fs.lstat(data,{bigint:true}),currentParent=await fs.lstat(parent,{bigint:true});
    if(diskHash.digest('hex')!==outcome.artifact.sha256||after.size!==before.size||after.mtimeNs!==before.mtimeNs||after.ctimeNs!==before.ctimeNs||identity(named)!==admitted||named.isSymbolicLink()||identity(currentParent)!==identity(directory))throw Error('保存文件或目录在核验期间发生变化');
    signal?.throwIfAborted();await fs.link(data,target);
    const publishedInfo=await fs.lstat(target,{bigint:true});if(identity(publishedInfo)!==admitted||publishedInfo.isSymbolicLink())throw Error('保存目标身份不符');
    await fs.unlink(data);const dir=await fs.open(parent,constants.O_RDONLY);try{await dir.sync();}finally{await dir.close();}
    return{state:'saved',path:target,transferId:outcome.request.transferId,bytes:outcome.artifact.bytes,sha256:outcome.artifact.sha256};
  }finally{
    await handle?.close();
    try{const current=await fs.lstat(data,{bigint:true});if(identity(current)!==admitted||current.isSymbolicLink())throw Error('导出清理文件身份不符');await fs.unlink(data);}catch(error){if(error.code!=='ENOENT')throw error;}
    await fs.rmdir(temporary);
    // An exclusively published destination remains user-owned even if a later durability check fails.
  }
}
module.exports={saveFilePull};
