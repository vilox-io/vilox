import {brandIosRunner} from './brand-ios-runner.mjs';
import {createHash} from 'node:crypto';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {cp,mkdir,readdir,copyFile,readFile,writeFile,stat,rm} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const exec=promisify(execFile);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const products=path.join(root,'ios-helper/build/Build/Products');
await exec('xcodebuild',['build-for-testing','-project',path.join(root,'ios-helper/VelaBridge.xcodeproj'),'-scheme','VelaBridge','-destination','generic/platform=iOS Simulator','-derivedDataPath',path.join(root,'ios-helper/build'),'CODE_SIGNING_ALLOWED=NO','-quiet'],{maxBuffer:8*1024*1024,timeout:300000});
const runs=(await readdir(products)).filter(name=>name.startsWith('VelaBridge_')&&name.endsWith('.xctestrun'));
if(runs.length!==1)throw Error('Expected exactly one current VelaBridge test configuration');
const runFile=runs[0];
if(!runFile)throw new Error('Vela iOS test runner was not built');
const target=path.join(root,'bin/ios-helper/Products');
await rm(target,{recursive:true,force:true});
await mkdir(path.join(target,'Debug-iphonesimulator'),{recursive:true});
for(const name of ['VelaBridgeHost.app','VelaBridgeUITests-Runner.app'])await cp(path.join(products,'Debug-iphonesimulator',name),path.join(target,'Debug-iphonesimulator',name),{recursive:true,force:true});
await brandIosRunner(path.join(target,'Debug-iphonesimulator/VelaBridgeUITests-Runner.app'),path.join(root,'assets/brand/vela-run.png'));
await copyFile(path.join(products,runFile),path.join(target,runFile));
const data=await stat(path.join(target,runFile));
const sourcePaths=[
  'ios-helper/Host/HostApp.swift',
  'ios-helper/Tests/BridgeUITests.swift',
  'ios-helper/VelaBridge.xcodeproj/project.pbxproj',
  'ios-helper/VelaBridge.xcodeproj/project.xcworkspace/contents.xcworkspacedata',
  'ios-helper/VelaBridge.xcodeproj/xcshareddata/xcschemes/VelaBridge.xcscheme',
  'ios-helper/project.yml',
  'scripts/build-ios-helper.mjs',
  'scripts/brand-ios-runner.mjs',
  'assets/brand/vela-run.png',
];
const sourceFiles={};
for(const relative of sourcePaths)sourceFiles[relative]=createHash('sha256').update(await readFile(path.join(root,relative))).digest('hex');
await writeFile(path.join(root,'bin/ios-helper/manifest.json'),JSON.stringify({protocol:1,runner:'dev.vela.bridge.tests.xctrunner',xctestrun:runFile,bytes:data.size,source:'Vela first-party XCTest bridge',build:'iOS Simulator',sourceFiles},null,2)+'\n');
console.log(`Vela Run iOS: ${runFile}`);
