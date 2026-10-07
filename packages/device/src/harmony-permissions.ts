import {ActionRejectedError} from './errors.js';
import {harmonyShell} from './harmony-transport.js';

export function harmonyPermissionState(output:string,appId:string,permission:string,userId:number){
 const start=output.indexOf('{');if(start<0)throw new ActionRejectedError('BundleManager did not return App permission state');
 const info=JSON.parse(output.slice(start));
 const users=Array.isArray(info.userInfo)?info.userInfo.filter((user:any)=>user.bundleUserInfo?.userId===userId):[];
 if(info.name!==appId||users.length!==1||users[0].bundleName!==appId||!Number.isSafeInteger(users[0].uid)||!Number.isSafeInteger(users[0].accessTokenId)||users[0].accessTokenId<=0)throw new ActionRejectedError('Harmony permission response does not belong to the selected App and user');
 if(!Array.isArray(info.reqPermissions)||!Array.isArray(info.reqPermissionStates)||info.reqPermissions.length!==info.reqPermissionStates.length||new Set(info.reqPermissions).size!==info.reqPermissions.length||info.reqPermissionStates.some((state:unknown)=>state!==0&&state!==-1))throw new ActionRejectedError('Harmony permission declarations and states are incomplete');
 const index=info.reqPermissions.indexOf(permission);if(index<0)throw new ActionRejectedError('Permission is not declared by the selected Harmony App');
 return{appId,permission,userId,uid:users[0].uid,accessTokenId:users[0].accessTokenId,granted:info.reqPermissionStates[index]===0,source:'harmony-bundle-manager' as const};
}

export async function readHarmonyPermission(deviceId:string,appId:string,permission:string,signal?:AbortSignal){
 const currentUser=async()=>{signal?.throwIfAborted();const text=await harmonyShell(deviceId,['aa','dump','-l']),users=[...text.matchAll(/^User ID #(\d+)\s*$/gm)];if(users.length!==1)throw new ActionRejectedError('Harmony active user identity is unavailable or ambiguous');const value=Number(users[0]![1]);if(!Number.isSafeInteger(value))throw new ActionRejectedError('Harmony active user identity is invalid');return value;};
 const before=await currentUser(),output=await harmonyShell(deviceId,['bm','dump','-n',appId,'-u',String(before)]);
 const result=harmonyPermissionState(output,appId,permission,before);if(await currentUser()!==before)throw new ActionRejectedError('Harmony active user changed while reading permission state');signal?.throwIfAborted();return result;
}
