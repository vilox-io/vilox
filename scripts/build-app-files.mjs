import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile} from 'node:fs/promises';import {createHash} from 'node:crypto';import path from 'node:path';
const repo=path.resolve(import.meta.dirname,'..'),source=path.join(repo,'packages/device/native/app-files'),exec=promisify(execFile);
if(process.argv.length!==2&&(process.argv.length!==4||process.argv[2]!=='--output'))throw Error('Usage: build-app-files.mjs [--output DIRECTORY]');
const output=process.argv.length===4?path.resolve(process.argv[3]):path.join(repo,'bin/app-files');
const version=(await exec('go',['version'],{cwd:source,timeout:10000})).stdout.trim();if(!/^go version go1\.27\.1\s/.test(version))throw Error('App files helper requires the declared Go1.27.1 compiler');
const sources=['packages/device/native/app-files/go.mod','packages/device/native/app-files/files.go','packages/device/native/app-files/gate.go','packages/device/native/app-files/main.go','packages/device/native/app-files/mutations.go','packages/device/native/app-files/protection.go','packages/device/native/app-files/transfers.go','packages/device/native/app-files/push.go','packages/device/native/app-files/push_cleanup.go','packages/device/native/app-files/push_input_linux.go','packages/device/native/app-files/push_input_darwin.go','packages/device/native/app-files/push_commit_darwin.go','packages/device/native/app-files/push_commit_linux.go','packages/device/native/app-files/push_commit_linux_amd64.go','packages/device/native/app-files/push_commit_linux_arm64.go','scripts/build-app-files.mjs'];const sha=bytes=>createHash('sha256').update(bytes).digest('hex'),sourceFiles={};
for(const name of sources)sourceFiles[name]=sha(await readFile(path.join(repo,name)));
const targets={};await mkdir(output,{recursive:true});
for(const [os,arch] of [['darwin','arm64'],['linux','arm64'],['linux','amd64']]){
 const key=os+'-'+arch,file=key+'/vela-app-files',destination=path.join(output,file);await mkdir(path.dirname(destination),{recursive:true});
 await exec('go',['build','-trimpath','-ldflags=-s -w','-o',destination,'.'],{cwd:source,env:{...process.env,GOOS:os,GOARCH:arch,CGO_ENABLED:'0'},timeout:120000,maxBuffer:4*1024*1024});
 const bytes=await readFile(destination);targets[key]={file,bytes:bytes.length,sha256:sha(bytes)};
}
for(const name of sources)if(sourceFiles[name]!==sha(await readFile(path.join(repo,name))))throw Error('App files source changed during native build');
await writeFile(path.join(output,'manifest.json'),JSON.stringify({protocol:1,gateProtocol:1,mutationProtocol:1,transferProtocol:1,pushProtocol:1,protectionProtocol:1,pushProtectionProtocol:1,pushStreamProtocol:1,pushCleanupProtocol:1,kind:'vela-app-files',goVersion:version,sourceFiles,targets},null,2)+'\n');console.log(JSON.stringify({output,targets}));
