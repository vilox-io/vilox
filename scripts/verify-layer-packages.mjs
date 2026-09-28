import {mkdtemp,writeFile,readFile} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import os from 'node:os';
import path from 'node:path';
const exec=promisify(execFile),root=await mkdtemp(path.join(os.tmpdir(),'vela-packages-'));
const run=(file,args,cwd=process.cwd())=>exec(file,args,{cwd,timeout:60000,maxBuffer:4*1024*1024});
const dependencies={},packedPackages={};
for(const name of ['device','wright']){
 const packed=JSON.parse((await run('npm',['pack','--workspace','@vela/'+name,'--pack-destination',root,'--json','--ignore-scripts'])).stdout)[0];
 dependencies['@vela/'+name]='file:'+path.join(root,packed.filename);
 packedPackages['node_modules/@vela/'+name]={...JSON.parse(await readFile(new URL('../packages/'+name+'/package.json',import.meta.url),'utf8')),resolved:dependencies['@vela/'+name],integrity:packed.integrity};
}
await writeFile(path.join(root,'package.json'),JSON.stringify({private:true,type:'module',dependencies}));
// Reuse the repository's exact transitive lock metadata; the clean directory has no node_modules or source links.
const lock=JSON.parse(await readFile(new URL('../package-lock.json',import.meta.url),'utf8'));
lock.packages['']={dependencies};
for(const key of Object.keys(lock.packages))if(key.startsWith('packages/')||lock.packages[key].link)delete lock.packages[key];
Object.assign(lock.packages,packedPackages);
await writeFile(path.join(root,'package-lock.json'),JSON.stringify(lock));
await run('npm',['install','--offline','--ignore-scripts','--no-audit','--no-fund'],root);
const smoke=`
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {openDeviceSession} from '@vela/device';
import {executeCase} from '@vela/wright';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
assert.equal(typeof openDeviceSession,'function');assert.equal(typeof executeCase,'function');
await assert.rejects(import('@vela/device/runtime'),{code:'ERR_PACKAGE_PATH_NOT_EXPORTED'});
const packageRoot=new URL('../',import.meta.resolve('@vela/device'));
const manifest=JSON.parse(await readFile(new URL('assets/mtest-helper.json',packageRoot),'utf8'));
const apk=await readFile(new URL('assets/mtest-helper.apk',packageRoot));
assert.equal(createHash('sha256').update(apk).digest('hex'),manifest.sha256);
const {DeviceClient}=await import('@vela/device/client');
const {deviceMain}=await import('@vela/device/cli');
const workspace=${JSON.stringify(path.join(root,'runtime'))};
try {
 // Starts only an empty owned daemon and asks its static capabilities; never lists or opens devices.
 await deviceMain(['capabilities','--home',workspace]);
 const transport=new StdioClientTransport({command:process.execPath,args:['--input-type=module','-e',"import {deviceMain} from '@vela/device/cli';await deviceMain(['mcp','--home',"+JSON.stringify(workspace)+"]);"],cwd:process.cwd(),stderr:'pipe'});
 const client=new Client({name:'vela-package-test',version:'1'});
 try{await client.connect(transport);const tools=await client.listTools();assert.equal(client.getServerVersion().name,'vela-device');assert.ok(tools.tools.some(t=>t.name==='device_snapshot'));console.log(JSON.stringify({sdk:true,wright:true,nativeAssetVerified:true,mcp:client.getServerVersion(),tools:tools.tools.length}));}
 finally{await client.close();}
} finally { const client=new DeviceClient(workspace);try{await client.call('shutdown');}finally{client.close();} }
`;
await writeFile(path.join(root,'smoke.mjs'),smoke);
const result=await run(process.execPath,['smoke.mjs'],root);
console.log(JSON.stringify({installedOutsideRepository:root,packages:dependencies,output:result.stdout},null,2));
