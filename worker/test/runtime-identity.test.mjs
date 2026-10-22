import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,readFile,rm,symlink,copyFile} from 'node:fs/promises';
import {join,dirname} from 'node:path';
import {tmpdir} from 'node:os';
import {fileURLToPath} from 'node:url';
import {spawn} from 'node:child_process';
import {createRuntimeManifest,verifyRuntimeManifest,runtimeBootstrapHash} from '../dist/runtime-identity.js';

async function put(root,path,value) {await mkdir(dirname(join(root,path)),{recursive:true});await writeFile(join(root,path),typeof value==='string'||Buffer.isBuffer(value)?value:JSON.stringify(value));}
async function publish(root) {const manifest=await createRuntimeManifest(root,'1.0.0');await put(root,'dist/runtime.json',manifest);return manifest;}
async function fixture(t) {
 const root=await mkdtemp(join(tmpdir(),'vilox-runtime-identity-'));t.after(()=>rm(root,{recursive:true,force:true}));
 await put(root,'package.json',{name:'@vilox/wright',version:'1.9.0',type:'module',exports:{'.':'./dist/index.js'},dependencies:{alpha:'1'},optionalDependencies:{optional:'1',absent:'1'},devDependencies:{developer:'1'}});
 for(const [path,body] of Object.entries({'dist/index.js':'export const test=()=>{};','dist/agent.js':'export const agent=1;','dist/generated/schema.json':'{"const":1}','dist/runner.js':'console.log("runner");'}))await put(root,path,body);
 await put(root,'node_modules/alpha/package.json',{name:'alpha',version:'1',dependencies:{beta:'1'},peerDependencies:{peer:'1',absentPeer:'1'},peerDependenciesMeta:{absentPeer:{optional:true}}});
 await put(root,'node_modules/alpha/index.js','export const alpha=1;');
 await put(root,'node_modules/alpha/node_modules/beta/package.json',{name:'beta',version:'1'});await put(root,'node_modules/alpha/node_modules/beta/data.wasm',Buffer.from([0,1,2,255]));
 for(const name of ['optional','peer','developer']) {await put(root,`node_modules/${name}/package.json`,{name,version:'1'});await put(root,`node_modules/${name}/index.js`,`export const value=${JSON.stringify(name)};`);}
 return root;
}

test('runtime closure includes transitive native/data/optional/peer files and excludes dev-only installation',async t=>{
 const root=await fixture(t),manifest=await publish(root);
 assert.ok(manifest.sdkFiles.some(f=>f.path==='dist/generated/schema.json'));
 const files=manifest.bootstrapFiles.map(f=>f.path);
 assert.ok(files.includes('node_modules/alpha/node_modules/beta/data.wasm'));
 assert.ok(files.includes('node_modules/optional/index.js'));assert.ok(files.includes('node_modules/peer/index.js'));
 assert.ok(!files.some(p=>p.includes('developer')||p.includes('absent')));
 assert.deepEqual(await verifyRuntimeManifest(root),manifest);
 await put(root,'node_modules/developer/index.js','unrelated development change');
 assert.deepEqual(await verifyRuntimeManifest(root),manifest);
 await rm(join(root,'node_modules/developer'),{recursive:true});
 assert.deepEqual(await createRuntimeManifest(root,'1.0.0'),manifest);
 assert.notEqual(runtimeBootstrapHash(manifest.bootstrapFilesHash,'a'.repeat(64)),runtimeBootstrapHash(manifest.bootstrapFilesHash,'b'.repeat(64)));
});

test('non-entry SDK changes fail the manifest, and rebuilding changes the frozen SDK identity',async t=>{
 const root=await fixture(t),old=await publish(root);
 await put(root,'dist/agent.js','export const agent=2;');
 await assert.rejects(verifyRuntimeManifest(root),/SDK_RUNTIME_HASH_MISMATCH/);
 const next=await publish(root);assert.notEqual(next.sdkHash,old.sdkHash);assert.notEqual(next.bootstrapFilesHash,old.bootstrapFilesHash);
 await put(root,'dist/generated/extra.json','{}');
 await assert.rejects(verifyRuntimeManifest(root),/SDK_RUNTIME_HASH_MISMATCH/);
});

test('dependency edits, additions and deletions cannot retain the bootstrap identity',async t=>{
 for(const change of ['edit','add','delete'])await t.test(change,async t=>{
  const root=await fixture(t),old=await publish(root);
  if(change==='edit')await put(root,'node_modules/alpha/node_modules/beta/data.wasm',Buffer.from([3]));
  if(change==='add')await put(root,'node_modules/alpha/new-file.js','extra');
  if(change==='delete')await rm(join(root,'node_modules/alpha/index.js'));
  await assert.rejects(verifyRuntimeManifest(root),/BOOTSTRAP_RUNTIME_HASH_MISMATCH/);
  const next=await publish(root);assert.equal(next.sdkHash,old.sdkHash);assert.notEqual(next.bootstrapFilesHash,old.bootstrapFilesHash);
 });
});

test('missing required dependencies and unknown package or internal symlinks fail closed',async t=>{
 for(const change of ['missing','package-link','file-link'])await t.test(change,async t=>{
  const root=await fixture(t);await publish(root);
  if(change==='missing')await rm(join(root,'node_modules/peer'),{recursive:true});
  else if(change==='package-link') {await rm(join(root,'node_modules/peer'),{recursive:true});await symlink(join(root,'node_modules/optional'),join(root,'node_modules/peer'),'dir');}
  else await symlink(join(root,'dist/index.js'),join(root,'node_modules/peer/link.js'));
  await assert.rejects(verifyRuntimeManifest(root),/RUNTIME_DEPENDENCY_MISSING|RUNTIME_MANIFEST_INVALID/);
 });
});

test('manifest cannot add paths outside the exact package root or omit a selected dependency file',async t=>{
 const root=await fixture(t),manifest=await publish(root);
 manifest.sdkFiles[0].path='../../outside';await put(root,'dist/runtime.json',manifest);
 await assert.rejects(verifyRuntimeManifest(root),/RUNTIME_MANIFEST_INVALID/);
 const next=await publish(root);next.bootstrapFiles.pop();await put(root,'dist/runtime.json',next);
 await assert.rejects(verifyRuntimeManifest(root),/BOOTSTRAP_RUNTIME_HASH_MISMATCH/);
});

function child(runner,args) {return new Promise((resolve,reject)=>{const p=spawn(process.execPath,[runner,...args],{stdio:['ignore','pipe','pipe']});let stdout='',stderr='';p.stdout.on('data',x=>stdout+=x);p.stderr.on('data',x=>stderr+=x);p.on('error',reject);p.on('close',code=>resolve({code,stdout,stderr}));});}
test('project SDK verifies its entire SDK without executing its installed dependencies, then redirects to one canonical runtime',async t=>{
 const root=await mkdtemp(join(tmpdir(),'vilox-project-sdk-'));t.after(()=>rm(root,{recursive:true,force:true}));
 const canonical=fileURLToPath(new URL('..',import.meta.url)),sdk=join(root,'node_modules/@vilox/wright');
 const manifest=JSON.parse(await readFile(join(canonical,'dist/runtime.json'),'utf8'));
 for(const f of manifest.sdkFiles){await mkdir(dirname(join(sdk,f.path)),{recursive:true});await copyFile(join(canonical,f.path),join(sdk,f.path));}
 await put(sdk,'dist/runtime.json',manifest);
 await put(root,'identity.vilox.ts',`import {test} from '@vilox/wright';test('identity',{requires:{title:'ui'}},async()=>{});`);
 await put(root,'input.json',{root,entryPoints:['identity.vilox.ts'],config:{}});
 const runner=join(canonical,'dist/runner.js');
 const valid=await child(runner,['collect',join(root,'input.json'),join(root,'snapshot.json')]);assert.equal(valid.code,0,valid.stdout+'\n'+valid.stderr);
 await put(sdk,'dist/agent.js',(await readFile(join(sdk,'dist/agent.js'),'utf8'))+'\n// changed beyond index.js\n');
 const invalid=await child(runner,['collect',join(root,'input.json'),join(root,'invalid.json')]);assert.notEqual(invalid.code,0);assert.match(invalid.stdout,/WORKER_FAILED/);
});
