import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const [manifest,lock]=await Promise.all([
  readFile(path.join(root,'package.json'),'utf8').then(JSON.parse),
  readFile(path.join(root,'package-lock.json'),'utf8').then(JSON.parse),
]);
const components=new Map();
for(const [location,entry] of Object.entries(lock.packages??{})){
  if(!location.startsWith('node_modules/')||entry.link||!entry.version)continue;
  const name=location.slice(location.lastIndexOf('node_modules/')+'node_modules/'.length);
  const encoded=name.startsWith('@')?name.split('/').map(encodeURIComponent).join('/') : encodeURIComponent(name);
  const ref=`pkg:npm/${encoded}@${entry.version}`,license=typeof entry.license==='string'?entry.license:undefined;
  components.set(ref,{type:'library',name,version:entry.version,'bom-ref':ref,purl:ref,...(license?{licenses:[/[() ]|\b(?:AND|OR|WITH)\b/.test(license)?{expression:license}:{license:{id:license}}]}:{})});
}
// Native dependencies come from the built proxy's module receipts, not an
// unrelated latest module registry or development-only test dependencies.
const native=(await promisify(execFile)('go',['version','-m',path.join(root,'bin','vilox-network')],{maxBuffer:1024*1024})).stdout;
for(const line of native.split('\n')){const match=/^\s+dep\s+(\S+)\s+(v\S+)\s+(h1:\S+)/.exec(line);if(!match)continue;const [,name,version,sum]=match,ref=`pkg:golang/${name}@${version}`;components.set(ref,{type:'library',name,version,'bom-ref':ref,purl:ref,properties:[{name:'go.sum',value:sum}],...(name==='go.etcd.io/bbolt'?{licenses:[{license:{id:'MIT'}}]}:{})});}
const inventory=[...components.values()].sort((a,b)=>a['bom-ref'].localeCompare(b['bom-ref']));
const bom={bomFormat:'CycloneDX',specVersion:'1.6',serialNumber:`urn:uuid:${crypto.randomUUID()}`,version:1,metadata:{timestamp:new Date().toISOString(),component:{type:'application',name:manifest.name,version:manifest.version,'bom-ref':`pkg:npm/${encodeURIComponent(manifest.name)}@${manifest.version}`}},components:inventory};
const output=path.join(root,'build','sbom.cdx.json');await mkdir(path.dirname(output),{recursive:true});await writeFile(output,JSON.stringify(bom,null,2)+'\n');console.log(output);
