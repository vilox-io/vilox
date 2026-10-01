import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';import {fileURLToPath} from 'node:url';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),exec=promisify(execFile);
const output=path.join(root,'outputs/foundation-packages');await mkdir(output,{recursive:true});
await exec('npm',['run','build:packages'],{cwd:root,maxBuffer:4*1024*1024});
await exec(process.execPath,['scripts/stage-device-assets.mjs'],{cwd:root});
const packages=[];
for(const name of ['device','wright','cli']){
 const {stdout}=await exec('npm',['pack','--json','--ignore-scripts','--pack-destination',output],{cwd:path.join(root,'packages',name),maxBuffer:4*1024*1024});const info=JSON.parse(stdout)[0];packages.push({name:info.name,version:info.version,file:info.filename,integrity:info.integrity,bytes:info.size});
}
await writeFile(path.join(output,'manifest.json'),JSON.stringify({packages,createdAt:new Date().toISOString(),published:false},null,2)+'\n');
console.log(JSON.stringify({directory:output,packages,published:false},null,2));
