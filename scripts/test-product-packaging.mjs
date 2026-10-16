import assert from 'node:assert/strict';
import {mkdtemp,mkdir,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {releaseProfile,releaseManifest,packageDirectories,excludedProductFile,assertSafePackageFiles,desktopBuilderArgs} from './pack-product.mjs';

test('one selected profile controls manifests, archives and business-only files without changing source',()=>{
 const source={name:'@vilox/workbench',version:'1.0.0',dependencies:{'@vilox/device':'1.0.0','@vilox/wright':'1.0.0'},optionalDependencies:{'@vilox/profile-bilibili':'1.0.0'},viloxProfiles:{bilibili:{module:'./dist/profile-bilibili-plugin.js',export:'createBilibiliProductPlugin'}},workspaces:['packages/device'],devDependencies:{electron:'44.4.5'},scripts:{build:'npm run build:ts'}};
 const original=structuredClone(source),core=releaseManifest(source);
 assert.equal(releaseProfile(),'core');assert.throws(()=>releaseProfile('all'));
 assert.equal(core.viloxDistribution,'core');assert.equal(core.viloxProfiles,undefined);assert.equal(core.optionalDependencies,undefined);assert.equal(core.workspaces,undefined);assert.equal(core.devDependencies,undefined);
 assert.deepEqual(core.dependencies,source.dependencies);assert.deepEqual(source,original);
 assert.deepEqual(packageDirectories('core'),['packages/device','packages/wright','.']);
 assert.equal(packageDirectories('bilibili').length,4);assert.deepEqual(releaseManifest(source,'bilibili').viloxProfiles,source.viloxProfiles);
 for(const file of ['dist/profile-bilibili-plugin.js','dist/profile-bilibili-plugin.d.ts','dist/profile-bilibili-plugin.js.map','docs/BILIBILI_AUTOMATION.md','skills/vilox-testing/references/bilibili.md']){assert.equal(excludedProductFile(file,'core'),true,file);assert.equal(excludedProductFile(file,'bilibili'),false,file);}
 for(const profile of ['core','bilibili']){
  for(const file of ['dist/tests/recovery.test.js','dist/tests/nested/index.js'])assert.equal(excludedProductFile(file,profile),true);
  for(const file of ['dist/cli.js','dist/mcp.js','skills/vilox-testing/SKILL.md','skills/vilox-testing/assets/vilox-icon.png','LICENSE','NOTICE','third_party/artemis/LICENSE'])assert.equal(excludedProductFile(file,profile),false);
 }
});

test('archives reject private signing files and test output while retaining native build source and notices',()=>{
 for(const file of ['../secret','/secret','dist/tests/index.js','node_modules/@vilox/device/dist/tests/x.js','user.keystore','.env.local','nested/key.pem','ios-wda/physical/Runner.app/a','output/result.json'])assert.throws(()=>assertSafePackageFiles([file]),undefined,file);
 assert.doesNotThrow(()=>assertSafePackageFiles(['dist/cli.js','assets/ios-wda/source/scripts/build-ios-wda.mjs','assets/notices/scrcpy/LICENSE','NOTICE']));
});

test('Desktop uses the staged product with explicit host Electron and absolute release configuration',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-builder-contract-'));
 try{
  await mkdir(path.join(root,'node_modules/electron'),{recursive:true});await writeFile(path.join(root,'node_modules/electron/package.json'),JSON.stringify({version:'44.4.5'}));
  const stage={product:path.join(root,'stage/workbench')};
  for(const production of [false,true]){
   const args=await desktopBuilderArgs(stage,path.join(root,'output'),{root,production});
   assert.equal(args[args.indexOf('--projectDir')+1],stage.product);assert.ok(args.includes('-c.electronVersion=44.4.5'));assert.ok(args.includes('-c.electronDist='+path.join(root,'node_modules/electron/dist')));
   if(production){assert.ok(args.includes('-c.extends='+path.join(root,'electron-builder.yml')));assert.ok(args.includes('-c.mac.entitlements='+path.join(root,'assets/entitlements.mac.plist')));}
  }
 }finally{await rm(root,{recursive:true,force:true});}
});
