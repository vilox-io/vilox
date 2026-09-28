import path from 'node:path';
import {fileURLToPath} from 'node:url';
/** Packaged Android assets by default. Device-specific iOS builds use an explicit assets root. */
export function nativeAssetsRoot(){return process.env.VELA_DEVICE_ASSETS??fileURLToPath(new URL('../assets/',import.meta.url));}
export function nativeAsset(...parts:string[]){return path.join(nativeAssetsRoot(),...parts);}
