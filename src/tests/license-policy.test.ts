import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,mkdir,cp,writeFile,symlink,rm} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';
import os from 'node:os';
import path from 'node:path';

const {licenseAllowed,licenseExceptions}=await import(new URL('../../scripts/license-policy.mjs',import.meta.url).href);
const run=promisify(execFile);
await test('SPDX choices, obligations and exceptions preserve identifiers and require exact approved terms',()=>{
 assert.equal(licenseAllowed('MIT or GPL-2.0'),true);
 assert.equal(licenseAllowed('(MIT OR GPL-2.0) AND Apache-2.0'),true);
 assert.equal(licenseAllowed('MIT AND GPL-2.0'),false);
 assert.equal(licenseAllowed('MIT WITH made-up-exception'),false);
 assert.equal(licenseAllowed('Apache-2.0 WITH LLVM-exception'),false);
 assert.equal(licenseAllowed('MIT OR made-up-license'),false);
 assert.equal(licenseAllowed('MIT extra'),false);
 const manifest={formatVersion:1,exceptions:[{packages:[{name:'native',version:'1.2.3'}],allow:['LGPL-3.0-or-later'],reason:'Pinned fixture'}]};
 const allow=licenseExceptions(manifest).get('native@1.2.3');
 assert.equal(licenseAllowed('Apache-2.0 and LGPL-3.0-or-later',allow),true);
 assert.equal(licenseAllowed('LGPL-3.0-or-later WITH GCC-exception-3.1',allow),false);
 assert.throws(()=>licenseExceptions({...manifest,exceptions:[{...manifest.exceptions[0],allow:['AGPL-3.0-only']}]}),/Forbidden/);
 assert.throws(()=>licenseExceptions({...manifest,exceptions:[{...manifest.exceptions[0],allow:['MIT OR LGPL-3.0-or-later']}]}),/composite/);
});

await test('the distribution license gate refuses installed optional gaps, stale version exceptions and vendored drift',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-license-policy-')),repo=fileURLToPath(new URL('../../',import.meta.url));
 const write=async(file:string,value:unknown)=>{const target=path.join(root,file);await mkdir(path.dirname(target),{recursive:true});await writeFile(target,typeof value==='string'?value:JSON.stringify(value));};
 const gate=async()=>{try{const result=await run(process.execPath,[path.join(root,'scripts/check-licenses.mjs')]);return{ok:true,text:result.stdout};}catch(error:any){return{ok:false,text:error.stderr};}};
 try{
  await mkdir(path.join(root,'scripts'));for(const file of ['check-licenses.mjs','license-policy.mjs'])await cp(path.join(repo,'scripts',file),path.join(root,'scripts',file));
  await mkdir(path.join(root,'node_modules'));await symlink(path.join(repo,'node_modules/spdx-expression-parse'),path.join(root,'node_modules/spdx-expression-parse'),'dir');
  await write('vendor/WebDriverAgent/UPSTREAM_COMMIT','a'.repeat(40));await write('vendor/WebDriverAgent/LICENSE','Apache-2.0');await write('vendor/WebDriverAgent/VILOX_PATCHES.md','Fixture');
  await write('vendor/source.txt','pinned source');await write('third_party/source-lock.json',{sources:[{project:'Fixture',license:'MIT',files:[{vendored:'vendor/source.txt',sha256:createHash('sha256').update('pinned source').digest('hex')}]}]});
  await write('third_party/license-exceptions.json',{formatVersion:1,exceptions:[]});
  const location='node_modules/optional-fixture',entry={version:'1.0.0',optional:true,os:['!'+process.platform]};
  await write('package-lock.json',{packages:{[location]:entry}});
  assert.equal((await gate()).ok,true,'Explicitly off-platform absent optional entries may be skipped');
  await write(location+'/package.json',{name:'optional-fixture',version:'1.0.0'});
  let result=await gate();assert.equal(result.ok,false);assert.match(result.text,/no declaration found/);
  await rm(path.join(root,location),{recursive:true,force:true});await write('package-lock.json',{packages:{[location]:{version:'1.0.0',optional:true}}});assert.equal((await gate()).ok,false,'Unclassified absence is not an exemption');
  const exception={formatVersion:1,exceptions:[{packages:[{name:'native',version:'1.2.3'}],allow:['LGPL-3.0-or-later'],reason:'Pinned fixture'}]};
  await write('third_party/license-exceptions.json',exception);await write('package-lock.json',{packages:{'node_modules/native':{version:'1.2.3',license:'Apache-2.0 AND LGPL-3.0-or-later'}}});assert.equal((await gate()).ok,true);
  await write('package-lock.json',{packages:{'node_modules/native':{version:'1.2.4',license:'LGPL-3.0-or-later'}}});result=await gate();assert.equal(result.ok,false);assert.match(result.text,/no locked package/);
  await write('package-lock.json',{packages:{'node_modules/native':{version:'1.2.3',license:'MIT'}}});result=await gate();assert.equal(result.ok,false);assert.match(result.text,/no longer needed/);
  await write('third_party/license-exceptions.json',{formatVersion:1,exceptions:[]});await write('vendor/source.txt','changed source');result=await gate();assert.equal(result.ok,false);assert.match(result.text,/hash mismatch/);
 }finally{await rm(root,{recursive:true,force:true});}
});
