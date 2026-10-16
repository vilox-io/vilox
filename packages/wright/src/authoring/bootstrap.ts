import {registerHooks} from 'node:module';
import {createHash} from 'node:crypto';
import {existsSync,readFileSync,realpathSync} from 'node:fs';
import {fileURLToPath,pathToFileURL} from 'node:url';
import path from 'node:path';

export interface BootstrapFile {url:string;sha256:string;format?:string}
export interface BootstrapRecording {files:Map<string,BootstrapFile>;inputs:Map<string,BootstrapFile>;close():void}
const key=Symbol.for('vilox.authoring.bootstrap');
const hash=(bytes:Uint8Array)=>createHash('sha256').update(bytes).digest('hex');
const canonical=(url:string)=>{const value=new URL(url);value.search='';value.hash='';return value.href;};
const recording:BootstrapRecording={files:new Map(),inputs:new Map(),close:()=>hooks.deregister()};
const input=(file:string)=>{const url=pathToFileURL(realpathSync(file)).href;recording.inputs.set(url,{url,sha256:hash(readFileSync(file))});};
function metadata(filename:string,packageName?:string){
 let directory=path.dirname(filename);
 for(;;){
  const file=path.join(directory,'package.json');
  if(existsSync(file)){
   input(file);
   if(!packageName)return;
   if(JSON.parse(readFileSync(file,'utf8')).name===packageName||directory.split(path.sep).join('/').endsWith('/node_modules/'+packageName))return;
  }
  const parent=path.dirname(directory);if(parent===directory)return;directory=parent;
 }
}

/** Only Node builtins precede this recorder. SDK and transitive modules are
 * recorded by actual loader traffic, including inherited ESM preloads. */
const hooks=registerHooks({
 resolve:(specifier,context,nextResolve)=>{
  const result=nextResolve(specifier,context);
  if(result.url.startsWith('file:')){
   const filename=fileURLToPath(canonical(result.url));metadata(filename);
   if(!specifier.startsWith('.')&&!specifier.startsWith('/')&&!/^[A-Za-z][A-Za-z0-9+.-]*:/.test(specifier)){
    const segments=specifier.split('/'),name=specifier.startsWith('@')?segments.slice(0,2).join('/'):segments[0];
    if(name)metadata(filename,name);
   }
  }
  if(context.parentURL?.startsWith('file:'))metadata(fileURLToPath(canonical(context.parentURL)));
  return result;
 },
 load:(url,context,nextLoad)=>{
  if(url.startsWith('node:'))return nextLoad(url,context);
  if(!url.startsWith('file:'))throw Object.assign(new Error('Code bootstrap requires file-backed modules; inline or network preloads cannot be frozen'),{code:'TEST_MODULE_UNDECLARED'});
  const value=canonical(url),result=nextLoad(url,context),source=result.source;
  const bytes=source==null?readFileSync(fileURLToPath(value)):typeof source==='string'?Buffer.from(source):ArrayBuffer.isView(source)?Buffer.from(source.buffer,source.byteOffset,source.byteLength):Buffer.from(source);
  metadata(fileURLToPath(value));recording.files.set(value,{url:value,sha256:hash(bytes),format:String(result.format)});return result;
 },
});
const own=canonical(import.meta.url);recording.files.set(own,{url:own,sha256:hash(readFileSync(fileURLToPath(own))),format:'module'});metadata(fileURLToPath(own));
Object.defineProperty(globalThis,key,{value:recording,configurable:false,writable:false});
