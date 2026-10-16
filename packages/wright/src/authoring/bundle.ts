import {registerHooks} from 'node:module';
import {readFileSync,existsSync,realpathSync,readdirSync} from 'node:fs';
import {fileURLToPath,pathToFileURL} from 'node:url';
import path from 'node:path';
import {digest,bytesHash} from '../identity.js';
import type {BootstrapRecording} from './bootstrap.js';

class BundleError extends Error {constructor(message:string,readonly code='TEST_INPUT_CHANGED'){super(message);}}

export interface BundleFile {url:string;sha256:string;format?:string}
export interface TestBundle {nodeVersion:string;files:BundleFile[];inputs:BundleFile[];hash:string}
const canonical=(url:string)=>{const value=new URL(url);value.search='';value.hash='';return value.href;};
const sourceBytes=(source:string|ArrayBuffer|ArrayBufferView)=>typeof source==='string'?Buffer.from(source):ArrayBuffer.isView(source)?Buffer.from(source.buffer,source.byteOffset,source.byteLength):Buffer.from(source);

/** A bundle records code actually loaded, resolution metadata, and declared lazy/data inputs.
 * Execution rejects drift before user modules run and again at load time. It is not a sandbox.
 */
export class SourceBundle {
  private readonly files=new Map<string,BundleFile>();
  private readonly inputs=new Map<string,BundleFile>();
  private readonly expectedFiles:Map<string,BundleFile>;
  private readonly expectedInputs:Map<string,BundleFile>;
  private readonly hooks:ReturnType<typeof registerHooks>;
  constructor(private readonly expected?:TestBundle){
    this.expectedFiles=new Map(expected?.files.map(file=>[file.url,file]));
    this.expectedInputs=new Map(expected?.inputs.map(file=>[file.url,file]));
    if(expected){
      if(expected.nodeVersion!==process.version)throw new BundleError('Test bundle Node runtime changed');
      for(const file of [...expected.files,...expected.inputs])this.verifyDisk(file);
    }
    const bootstrap=(globalThis as Record<symbol,unknown>)[Symbol.for('vilox.authoring.bootstrap')] as BootstrapRecording|undefined;
    if(!bootstrap)throw new BundleError('Code collection and execution require the early bootstrap recorder');
    bootstrap.close();
    for(const file of bootstrap.files.values()){
      const wanted=this.expectedFiles.get(file.url)??this.expectedInputs.get(file.url);
      if(this.expected&&(!wanted||wanted.sha256!==file.sha256||wanted.format!==undefined&&wanted.format!==file.format))throw new BundleError(`Test bundle bootstrap module changed or undeclared: ${fileURLToPath(file.url)}`);
      this.files.set(file.url,{...file});
    }
    for(const file of bootstrap.inputs.values()){
      const wanted=this.expectedInputs.get(file.url)??this.expectedFiles.get(file.url);
      if(this.expected&&(!wanted||wanted.sha256!==file.sha256))throw new BundleError(`Test bundle bootstrap metadata changed or undeclared: ${fileURLToPath(file.url)}`);
      this.inputs.set(file.url,{...file});
    }
    this.hooks=registerHooks({resolve:(specifier,context,nextResolve)=>{
      const resolved=nextResolve(specifier,context),api=new URL('../index.js',import.meta.url).href;
      if(specifier!=='@vilox/wright'||canonical(resolved.url)===api)return resolved;
      // The Service owns the DSL context. A project's separate installation of
      // the same public SDK must not create a second test/fixture registry.
      let directory=path.dirname(fileURLToPath(resolved.url)),manifest:string|undefined;
      for(;;){const file=path.join(directory,'package.json');if(existsSync(file)&&JSON.parse(readFileSync(file,'utf8')).name==='@vilox/wright'){manifest=file;break;}const parent=path.dirname(directory);if(parent===directory)break;directory=parent;}
      if(!manifest)throw new BundleError('Cannot identify the project ViloxWright SDK');
      this.input(manifest);this.input(fileURLToPath(resolved.url));
      const selected=JSON.parse(readFileSync(manifest,'utf8')),host=JSON.parse(readFileSync(new URL('../../package.json',import.meta.url),'utf8'));
      if(selected.version!==host.version)throw new BundleError(`Project ViloxWright ${selected.version} differs from Service ${host.version}; install matching SDK versions`);
      return nextResolve(api,context);
    },load:(url,context,nextLoad)=>{
      if(!url.startsWith('file:')){
        if(url.startsWith('node:'))return nextLoad(url,context);
        throw new BundleError('Test bundles require file-backed modules; inline or network modules cannot be frozen');
      }
      const key=canonical(url),expectedFile=this.expectedFiles.get(key)??this.expectedInputs.get(key);
      if(this.expected&&!expectedFile)throw new BundleError(`Module is outside the frozen test bundle; declare lazy modules in config.inputs: ${fileURLToPath(key)}`,'TEST_MODULE_UNDECLARED');
      this.packageMetadata(fileURLToPath(key));
      const result=nextLoad(url,context);
      // JSON/CJS loaders may omit source. Read the same file only for the identity check.
      const bytes=result.source==null?readFileSync(fileURLToPath(key)):sourceBytes(result.source);
      const file:BundleFile={url:key,sha256:bytesHash(bytes),format:String(result.format)};
      if(expectedFile&&(file.sha256!==expectedFile.sha256||expectedFile.format!==undefined&&file.format!==expectedFile.format))throw new BundleError(`Test bundle module changed: ${fileURLToPath(key)}`);
      this.files.set(key,file);return result;
    }});
  }
  private verifyDisk(file:BundleFile){
    if(bytesHash(readFileSync(fileURLToPath(file.url)))!==file.sha256)throw new BundleError(`Test bundle input changed: ${fileURLToPath(file.url)}`);
  }
  private input(filename:string){
    filename=realpathSync(filename);
    const url=pathToFileURL(filename).href,file={url,sha256:bytesHash(readFileSync(filename))};
    if(this.expected){const wanted=this.expectedInputs.get(url)??this.expectedFiles.get(url);if(!wanted||wanted.sha256!==file.sha256)throw new BundleError(`Test bundle input changed or undeclared: ${filename}`);}
    this.inputs.set(url,file);
  }
  private packageMetadata(filename:string){
    let directory=path.dirname(filename);
    while(true){const file=path.join(directory,'package.json');if(existsSync(file)){this.input(file);return;}const parent=path.dirname(directory);if(parent===directory)return;directory=parent;}
  }
  declareInputs(root:string,names:readonly string[]){
    const runtimeFiles=(directory:string)=>{for(const entry of readdirSync(directory,{withFileTypes:true})){const file=path.join(directory,entry.name);if(entry.isDirectory())runtimeFiles(file);else if(/\.(?:js|mjs|cjs|json)$/.test(entry.name))this.input(file);}};
    for(const directory of [fileURLToPath(new URL('../',import.meta.url)),path.dirname(fileURLToPath(import.meta.resolve('@vilox/device')))]){runtimeFiles(directory);this.packageMetadata(path.join(directory,'index.js'));}
    for(const name of names){const file=path.resolve(root,name);this.input(file);this.packageMetadata(file);}
    for(const name of ['package.json','package-lock.json','pnpm-lock.yaml','yarn.lock']){const file=path.join(root,name);if(existsSync(file))this.input(file);}
  }
  seal(root:string,configuration:unknown,testFiles:readonly string[]):TestBundle{
    const files=[...this.files.values()].sort((a,b)=>a.url.localeCompare(b.url)),inputs=[...this.inputs.values()].sort((a,b)=>a.url.localeCompare(b.url));
    const identity=(file:BundleFile)=>({...file,url:path.relative(root,fileURLToPath(file.url)).split(path.sep).join('/')});
    const hash=digest({nodeVersion:process.version,configuration,testFiles:testFiles.map(file=>path.relative(root,file).split(path.sep).join('/')),files:files.map(identity),inputs:inputs.map(identity)});
    if(this.expected&&hash!==this.expected.hash)throw new BundleError('Test bundle configuration, module graph or test inventory changed');
    return{nodeVersion:process.version,files,inputs,hash};
  }
  verify(){for(const file of [...this.files.values(),...this.inputs.values()])this.verifyDisk(file);}
  readDeclaredInput(filename:string){
    const url=pathToFileURL(realpathSync(filename)).href,file=this.expectedInputs.get(url)??this.inputs.get(url);
    if(!file)throw new BundleError('Screenshot baseline must be declared in config.inputs','TEST_INPUT_UNDECLARED');
    this.verifyDisk(file);const bytes=readFileSync(fileURLToPath(url));
    if(bytes.length>8*1024*1024)throw new BundleError('Screenshot baseline exceeds 8 MiB');
    return{bytes,sha256:file.sha256};
  }
  close(){this.hooks.deregister();}
}
