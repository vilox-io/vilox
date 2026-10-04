import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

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
const inventory=[...components.values()].sort((a,b)=>a['bom-ref'].localeCompare(b['bom-ref']));
const bom={bomFormat:'CycloneDX',specVersion:'1.6',serialNumber:`urn:uuid:${crypto.randomUUID()}`,version:1,metadata:{timestamp:new Date().toISOString(),component:{type:'application',name:manifest.name,version:manifest.version,'bom-ref':`pkg:npm/${encodeURIComponent(manifest.name)}@${manifest.version}`}},components:inventory};
const output=path.join(root,'build','sbom.cdx.json');await mkdir(path.dirname(output),{recursive:true});await writeFile(output,JSON.stringify(bom,null,2)+'\n');console.log(output);
