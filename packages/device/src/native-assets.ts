import path from 'node:path';
import {fileURLToPath} from 'node:url';
/** Shipped native resources resolve identically in npm consumers and Desktop. */
export function nativeAssetsRoot(){
 if(process.env.VELA_DEVICE_ASSETS)return process.env.VELA_DEVICE_ASSETS;
 const packageRoot=fileURLToPath(new URL('../assets/',import.meta.url));
 const marker=path.sep+'app.asar'+path.sep,index=packageRoot.indexOf(marker);
 return index>=0?path.join(packageRoot.slice(0,index),'native-assets'):packageRoot;
}
export function nativeAsset(...parts:string[]){return path.join(nativeAssetsRoot(),...parts);}
