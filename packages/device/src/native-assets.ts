import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {createHash} from 'node:crypto';
import {constants,type BigIntStats} from 'node:fs';
import {lstat,open,readdir,realpath} from 'node:fs/promises';
import {z} from 'zod';
/** Shipped native resources resolve identically in npm consumers and Desktop. */
export function nativeAssetsRoot(){
 if(process.env.VILOX_DEVICE_ASSETS)return process.env.VILOX_DEVICE_ASSETS;
 const packageRoot=fileURLToPath(new URL('../assets/',import.meta.url));
 const marker=path.sep+'app.asar'+path.sep,index=packageRoot.indexOf(marker);
 return index>=0?path.join(packageRoot.slice(0,index),'native-assets'):packageRoot;
}
export function nativeAsset(...parts:string[]){return path.join(nativeAssetsRoot(),...parts);}

const assetPath=z.string().min(1).refine(value=>!path.posix.isAbsolute(value)&&!path.win32.isAbsolute(value)&&!/[\\:\u0000-\u001f\u007f]/.test(value)&&value.split('/').every(part=>part!==''&&part!=='.'&&part!=='..'&&!/[. ]$/.test(part)),'Native asset path must be canonical and relative');
const inventorySchema=z.object({schema:z.literal(1),kind:z.literal('vilox-native-assets'),files:z.array(z.object({path:assetPath,bytes:z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER),sha256:z.string().regex(/^[a-f0-9]{64}$/)}).strict()).min(1).max(50000)}).strict();
interface AssetEntry {path:string;file:string;kind:'file'|'directory';stamp:string}
export interface NativeAssetsIdentity {algorithm:'sha256';scope:'vilox-native-assets';digest:string;files:number;bytes:number}
const stamp=(stat:BigIntStats)=>[stat.dev,stat.ino,stat.size,stat.mtimeNs,stat.ctimeNs,stat.mode].join(':');

/** Verify declared bytes and the complete regular-file set on every read. A manifest
 * cannot authorize stale products, and filesystem paths never enter content identity. */
export async function nativeAssetsIdentity(directory=nativeAssetsRoot()):Promise<NativeAssetsIdentity>{
 try{
  const initial=await lstat(directory,{bigint:true});
  if(!initial.isDirectory()||initial.isSymbolicLink())throw Error('Asset root must be a regular directory');
  const root=await realpath(directory);
  const inventory=async()=>{
   const entries:AssetEntry[]=[];
   const visit=async(file:string,relative:string)=>{
    const stat=await lstat(file,{bigint:true});
    if(stat.isSymbolicLink()||!stat.isFile()&&!stat.isDirectory())throw Error('Asset is not a regular file or directory: '+relative);
    if(entries.length>=50000)throw Error('Native asset inventory exceeds 50000 entries');
    if(await realpath(file)!==path.join(root,...relative.split('/')))throw Error('Asset escaped its canonical root: '+relative);
    entries.push({path:relative,file,kind:stat.isFile()?'file':'directory',stamp:stamp(stat)});
    if(stat.isDirectory())for(const name of (await readdir(file)).sort()){
     const child=relative?relative+'/'+name:name;assetPath.parse(child);await visit(path.join(file,name),child);
    }
   };
   await visit(root,'');return entries;
  };
  const before=await inventory();
  if(before[0]?.stamp!==stamp(initial))throw Error('Native asset root changed before verification');
  const read=async(entry:AssetEntry,buffered=false)=>{
   const handle=await open(entry.file,constants.O_RDONLY|constants.O_NOFOLLOW);
   try{
    const initial=await handle.stat({bigint:true});
    if(!initial.isFile()||stamp(initial)!==entry.stamp)throw Error('Native asset changed before reading: '+entry.path);
    const hash=createHash('sha256');let bytes=0,data:Buffer|undefined;
    if(buffered){data=await handle.readFile();bytes=data.length;hash.update(data);}
    else for await(const chunk of handle.createReadStream({autoClose:false})){bytes+=chunk.length;hash.update(chunk);}
    if(stamp(await handle.stat({bigint:true}))!==entry.stamp)throw Error('Native asset changed while reading: '+entry.path);
    return{path:entry.path,bytes,sha256:hash.digest('hex'),data};
   }finally{await handle.close();}
  };
  const manifestEntry=before.find(entry=>entry.path==='inventory.json'&&entry.kind==='file');
  if(!manifestEntry)throw Error('A current inventory.json is required');
  const manifest=inventorySchema.parse(JSON.parse((await read(manifestEntry,true)).data!.toString('utf8')));
  const expected=new Map(manifest.files.map(file=>[file.path,file]));
  if(expected.size!==manifest.files.length||expected.has('inventory.json'))throw Error('Native asset inventory contains duplicate or self-referencing paths');
  const files=before.filter(entry=>entry.kind==='file'&&entry.path!=='inventory.json');
  if(files.length!==expected.size||files.some(entry=>!expected.has(entry.path)))throw Error('Native asset file membership differs from inventory');
  const measured:Array<{path:string;bytes:number;sha256:string}>=[];let next=0,failed=false;
  // Bound open handles, but settle every admitted read before returning a failure.
  const readers=await Promise.allSettled(Array.from({length:Math.min(8,files.length)},async()=>{
   while(!failed){const index=next++;if(index>=files.length)return;const entry=files[index]!;
    try{
     const actual=await read(entry),declared=expected.get(entry.path)!;
     if(actual.bytes!==declared.bytes||actual.sha256!==declared.sha256)throw Error('Native asset bytes/hash differs from inventory: '+entry.path);
     measured[index]={path:actual.path,bytes:actual.bytes,sha256:actual.sha256};
    }catch(error){failed=true;throw error;}
   }
  }));
  const failure=readers.find(result=>result.status==='rejected');if(failure?.status==='rejected')throw failure.reason;
  if(JSON.stringify(before)!==JSON.stringify(await inventory())||await realpath(directory)!==root)throw Error('Native asset inventory changed during byte verification');
  measured.sort((a,b)=>a.path<b.path?-1:a.path>b.path?1:0);
  const bytes=measured.reduce((total,file)=>total+file.bytes,0);if(!Number.isSafeInteger(bytes))throw Error('Native asset total size is invalid');
  return{algorithm:'sha256',scope:'vilox-native-assets',digest:createHash('sha256').update(JSON.stringify({schema:manifest.schema,kind:manifest.kind,files:measured})).digest('hex'),files:measured.length,bytes};
 }catch(cause){throw Object.assign(new Error('Native assets validation failed: '+(cause instanceof Error?cause.message:String(cause)),{cause}),{code:'NATIVE_ASSETS_INVALID'});}
}
