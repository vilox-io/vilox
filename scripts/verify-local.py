#!/usr/bin/env python3
"""Reproducible local acceptance only. Never discovers, installs or drives a physical device."""
from pathlib import Path
import argparse,concurrent.futures,hashlib,importlib.util,json,os,subprocess,tempfile,time
ROOT=Path(__file__).resolve().parent.parent
p=argparse.ArgumentParser();p.add_argument('--native-builds',action='store_true');args=p.parse_args()
BASE=ROOT/'.checks/verification';BASE.mkdir(parents=True,exist_ok=True)
OUT=Path(tempfile.mkdtemp(prefix='run-',dir=BASE))
spec=importlib.util.spec_from_file_location('source_manifest',ROOT/'scripts/source-manifest.py');source=importlib.util.module_from_spec(spec);spec.loader.exec_module(source)
before=source.manifest();(OUT/'source-before.json').write_text(json.dumps(before,indent=2)+'\n')
results=[]
def run(name,command,cwd=ROOT,env=None):
 start=time.time();log=OUT/(name+'.log')
 with log.open('wb') as out:process=subprocess.run(command,cwd=cwd,env=env,stdout=out,stderr=subprocess.STDOUT)
 value={'name':name,'command':command,'cwd':str(cwd),'exitCode':process.returncode,'durationSeconds':round(time.time()-start,3),'log':str(log),'logSha256':hashlib.file_digest(log.open('rb'),'sha256').hexdigest()};print(name,process.returncode,flush=True);return value
jobs=[('layout',['python3','scripts/check-layout.py'],ROOT,None),('contracts',['python3','contracts/generate.py','--check'],ROOT,None),('go',['sh','-c','go vet ./... && go test -race ./...'],ROOT/'engine',None),('worker',['npm','test'],ROOT/'worker',None),('desktop',['sh','-c','npm run build && npm test'],ROOT/'desktop',None)]
environment={**os.environ,'PATH':str(ROOT/'.toolchains/rust/bin')+os.pathsep+str(ROOT/'.toolchains/node/bin')+os.pathsep+os.environ.get('PATH','')}
# Rust bridge unit checks do not bundle or validate distribution payloads.
environment['TAURI_CONFIG']=(ROOT/'desktop/src-tauri/tauri.unit.conf.json').read_text()
jobs.append(('rust',['sh','-c','node packaging/build-icons.mjs && cargo fmt --check --manifest-path desktop/src-tauri/Cargo.toml && cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml'],ROOT,environment))
with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
 for result in pool.map(lambda job:run(*job),jobs):results.append(result)
if all(x['exitCode']==0 for x in results):
 results.append(run('studio-binaries',['sh','-c','mkdir -p ../dist && go build -o ../dist/viloxd ./cmd/viloxd && go build -o ../dist/vilox ./cmd/vilox && go build -o ../dist/vilox-dev-bridge ./cmd/vilox-dev-bridge'],ROOT/'engine'))
 if results[-1]['exitCode']==0:
  for name,script in [('end-to-end','smoke.py'),('parallel-cancel','parallel-cancel.py')]:results.append(run(name,['python3','scripts/'+script]))
if args.native_builds:
 native=[('android',[str(ROOT/'.toolchains/gradle-8.13/bin/gradle'),'-p','device/android',':app:testDebugUnitTest',':app:assembleDebug',':fixture:assembleDebug','--no-daemon'],ROOT,None),('ios',['xcodebuild','-project','device/ios/Vilox.xcodeproj','-scheme','ViloxAutomation','-sdk','iphonesimulator','-destination','generic/platform=iOS Simulator','-derivedDataPath','.checks/ios-derived','CODE_SIGNING_ALLOWED=NO','build-for-testing'],ROOT,None),('ios-fixture',['xcodebuild','-project','device/ios/Vilox.xcodeproj','-scheme','ViloxFixture','-sdk','iphonesimulator','-destination','generic/platform=iOS Simulator','-derivedDataPath','.checks/ios-fixture-derived','CODE_SIGNING_ALLOWED=NO','build'],ROOT,None),('harmony-status',['python3','scripts/build-harmony.py','--target','default'],ROOT,None),('harmony-runner',['python3','scripts/build-harmony.py','--target','ohosTest'],ROOT,None),('harmony-fixture',['python3','scripts/build-harmony.py','--project','fixtures/harmony','--target','default'],ROOT,None)]
 # Do not overlap SDK builds against the same project outputs.
 for job in native:results.append(run(*job))
after=source.manifest();(OUT/'source-after.json').write_text(json.dumps(after,indent=2)+'\n')
unchanged=before['sourceTreeSha256']==after['sourceTreeSha256']
report={'physicalDevicesExecuted':False,'productionDeployed':False,'sourceBeforeSha256':before['sourceTreeSha256'],'sourceAfterSha256':after['sourceTreeSha256'],'sourceUnchanged':unchanged,'success':unchanged and all(x['exitCode']==0 for x in results),'results':results}
(OUT/'results.json').write_text(json.dumps(report,indent=2)+'\n')
(BASE/'latest.json').write_text(json.dumps({'report':str(OUT/'results.json'),'sourceTreeSha256':after['sourceTreeSha256'],'success':report['success']},indent=2)+'\n')
print('local acceptance',report['success'],'report',str(OUT/'results.json'));raise SystemExit(0 if report['success'] else 1)
