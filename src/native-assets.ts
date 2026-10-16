import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {nativeAsset} from '@vilox/device/integration';

/** CLI and Desktop resolve the same shipped native resources, including in asar. */
export function networkBinary(dist=path.dirname(fileURLToPath(import.meta.url))){
 if(process.env.VILOX_NETWORK_BINARY)return process.env.VILOX_NETWORK_BINARY;
 const binary=path.resolve(dist,'../bin/vilox-network'),marker=path.sep+'app.asar'+path.sep,index=binary.indexOf(marker);
 return index>=0?path.join(binary.slice(0,index),'bin','vilox-network'):binary;
}
export function helperApk(){return process.env.VILOX_HELPER_APK??nativeAsset('vilox-helper.apk');}
