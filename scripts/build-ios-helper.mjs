import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {cp,mkdir,readdir,copyFile,writeFile,stat} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const exec=promisify(execFile);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const products=path.join(root,'ios-helper/build/Build/Products');
await exec('xcodebuild',['build-for-testing','-project',path.join(root,'ios-helper/MTestBridge.xcodeproj'),'-scheme','MTestBridge','-destination','generic/platform=iOS Simulator','-derivedDataPath',path.join(root,'ios-helper/build'),'CODE_SIGNING_ALLOWED=NO','-quiet'],{maxBuffer:8*1024*1024,timeout:300000});
const runFile=(await readdir(products)).find(name=>name.endsWith('.xctestrun'));
if(!runFile)throw new Error('MTest iOS test runner was not built');
const target=path.join(root,'bin/ios-helper/Products');
await mkdir(path.join(target,'Debug-iphonesimulator'),{recursive:true});
for(const name of ['MTestBridgeHost.app','MTestBridgeUITests-Runner.app'])await cp(path.join(products,'Debug-iphonesimulator',name),path.join(target,'Debug-iphonesimulator',name),{recursive:true,force:true});
await copyFile(path.join(products,runFile),path.join(target,runFile));
const data=await stat(path.join(target,runFile));
await writeFile(path.join(root,'bin/ios-helper/manifest.json'),JSON.stringify({protocol:1,runner:'dev.mtest.bridge.tests.xctrunner',xctestrun:runFile,bytes:data.size,source:'MTest first-party XCTest bridge',build:'iOS Simulator'},null,2)+'\n');
console.log(`MTest iOS helper: ${runFile}`);
