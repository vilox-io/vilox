import type {Device} from './contracts.js';

/** Only native facts observed by the owning Driver can establish a replay context. */
export function establishedRuntimeContext(context:Record<string,unknown>,device:Device){
  const fact=(value:unknown):boolean=>value!==null&&value!==undefined&&(typeof value==='string'?Boolean(value.trim()):typeof value==='number'?Number.isFinite(value):typeof value==='boolean'?true:Array.isArray(value)?value.every(fact):typeof value==='object'?Object.keys(value as object).length>0&&Object.values(value as object).every(fact):false);
  const required=device.platform==='android'?['os','display','density','theme','font','locale','appLocale']:device.platform==='harmony'?['os','uitest','model','backend']:device.kind==='simulator'?['os','model','display','locale','languages','theme','font']:['os','build','model','developerMode','source'];
  if(!required.every(key=>fact(context[key]))||!Object.values(context).every(fact))return false;
  if(device.platform!=='ios')return true;
  const backend=context.nativeBackend as Record<string,unknown>|undefined,content=backend?.contentIdentity as Record<string,unknown>|undefined;
  return backend?.name==='vilox-vendored-wda'&&backend.kind===device.kind&&typeof backend.bundleId==='string'&&Boolean(backend.bundleId.trim())&&typeof backend.upstreamCommit==='string'&&/^[a-f0-9]{40}$/.test(backend.upstreamCommit)&&typeof backend.sourceDigest==='string'&&/^[a-f0-9]{64}$/.test(backend.sourceDigest)&&content?.algorithm==='sha256'&&content.scope==='wda-products'&&typeof content.digest==='string'&&/^[a-f0-9]{64}$/.test(content.digest)&&Number.isSafeInteger(content.files)&&Number(content.files)>0&&Number.isSafeInteger(content.bytes)&&Number(content.bytes)>0;
}
