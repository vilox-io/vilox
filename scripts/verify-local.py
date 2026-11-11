#!/usr/bin/env python3
"""Reproducible local acceptance only. Never discovers, installs or drives a physical device."""
from pathlib import Path
import argparse,concurrent.futures,hashlib,importlib.util,json,os,subprocess,tempfile,time
ROOT=Path(__file__).resolve().parent.parent
p=argparse.ArgumentParser();p.add_argument('--native-builds',action='store_true');p.add_argument('--sign-identity',help='explicit local Apple identity for the newly built idle binaries');args=p.parse_args()
BASE=ROOT/'.checks/verification';BASE.mkdir(parents=True,exist_ok=True)
OUT=Path(tempfile.mkdtemp(prefix='run-',dir=BASE))
spec=importlib.util.spec_from_file_location('source_manifest',ROOT/'scripts/source-manifest.py');source=importlib.util.module_from_spec(spec);spec.loader.exec_module(source)
before=None
results=[]
def run(name,command,cwd=ROOT,env=None):
 start=time.time();log=OUT/(name+'.log')
 with log.open('wb') as out:
  try:code=subprocess.run(command,cwd=cwd,env=env,stdout=out,stderr=subprocess.STDOUT).returncode
  except OSError as error:
   code=127 if isinstance(error,FileNotFoundError) else 126
   out.write(('Cannot execute '+command[0]+': '+str(error)+'\n').encode())
 value={'name':name,'command':command,'cwd':str(cwd),'exitCode':code,'durationSeconds':round(time.time()-start,3),'log':str(log),'logSha256':hashlib.file_digest(log.open('rb'),'sha256').hexdigest()};print(name,code,flush=True);return value
def finish(blocked_before_build=False):
 after=source.manifest();(OUT/'source-after.json').write_text(json.dumps(after,indent=2)+'\n')
 frozen=before if before is not None else after
 if before is None:(OUT/'source-before.json').write_text(json.dumps(frozen,indent=2)+'\n')
 unchanged=frozen['sourceTreeSha256']==after['sourceTreeSha256']
 report={'physicalDevicesExecuted':False,'productionDeployed':False,'sourceFrozen':before is not None,'sourceBeforeSha256':frozen['sourceTreeSha256'],'sourceAfterSha256':after['sourceTreeSha256'],'sourceUnchanged':unchanged,'success':before is not None and unchanged and all(x['exitCode']==0 for x in results),'results':results}
 if blocked_before_build:report['blockedBeforeBuild']=True
 (OUT/'results.json').write_text(json.dumps(report,indent=2)+'\n')
 (BASE/'latest.json').write_text(json.dumps({'report':str(OUT/'results.json'),'sourceTreeSha256':after['sourceTreeSha256'],'success':report['success']},indent=2)+'\n')
 print('local acceptance',report['success'],'report',str(OUT/'results.json'));return 0 if report['success'] else 1
# npm test/build rewrites the SDK/frontend used by a running local Engine.
# Reject before any build or test command, including optional native builds.
results.append(run('studio-runtime-idle',['python3','packaging/local_signing.py','--check-idle','--binaries',str(ROOT/'dist')]))
if results[-1]['exitCode']!=0:raise SystemExit(finish(blocked_before_build=True))
# Generated source material belongs to the preparation phase, before acceptance
# freezes all source bytes. HAP checks below may verify it but never replace it.
if args.native_builds:
 preparation_before=source.manifest();(OUT/'source-preparation-before.json').write_text(json.dumps(preparation_before,indent=2)+'\n')
 results.append(run('harmony-bridge-material',['python3','scripts/build-harmony.py','--bridge-only']))
 preparation_after=source.manifest();(OUT/'source-preparation-after.json').write_text(json.dumps(preparation_after,indent=2)+'\n')
 allowed={'device/harmony/entry/src/main/resources/rawfile/vilox-uitest-bridge-'+abi+'.so' for abi in ('arm64','x86_64')}
 previous={item['path']:item for item in preparation_before['files']};current={item['path']:item for item in preparation_after['files']}
 changed=sorted(name for name in previous.keys()|current.keys() if previous.get(name)!=current.get(name));unexpected=sorted(set(changed)-allowed)
 checked={'name':'harmony-bridge-inputs','command':[],'cwd':str(ROOT),'exitCode':1 if unexpected else 0,'allowedGeneratedPaths':sorted(allowed),'changedPaths':changed,'unexpectedChangedPaths':unexpected,'sourceBeforeSha256':preparation_before['sourceTreeSha256'],'sourceAfterSha256':preparation_after['sourceTreeSha256']}
 check_log=OUT/'harmony-bridge-inputs.json';check_log.write_text(json.dumps(checked,indent=2)+'\n');checked['log']=str(check_log);checked['logSha256']=hashlib.sha256(check_log.read_bytes()).hexdigest();results.append(checked)
 if any(item['exitCode']!=0 for item in results):raise SystemExit(finish())
 before=preparation_after
if before is None:before=source.manifest()
(OUT/'source-before.json').write_text(json.dumps(before,indent=2)+'\n')
# Process integration checks share this Mac with SDKs and simulators.
# Bound package concurrency instead of changing their production deadlines.
jobs=[('requirements',['python3','scripts/coverage-matrix.py','--check','--check-links','--self-test'],ROOT,None),('layout',['python3','scripts/check-layout.py'],ROOT,None),('contracts',['python3','contracts/generate.py','--check'],ROOT,None),('packaging',['python3','-m','unittest','discover','-s','packaging/test','-p','test_*.py'],ROOT,None),('go',['sh','-c','go mod tidy -diff && go mod verify && go vet -p=2 ./... && go test -race -p=2 ./...'],ROOT/'engine',None),('desktop',['sh','-c','npm run build && npm test'],ROOT/'desktop',None)]
environment={**os.environ,'PATH':str(ROOT/'.toolchains/rust/bin')+os.pathsep+str(ROOT/'.toolchains/node/bin')+os.pathsep+os.environ.get('PATH','')}
# Rust bridge unit checks do not bundle or validate distribution payloads.
environment['TAURI_CONFIG']=(ROOT/'desktop/src-tauri/tauri.unit.conf.json').read_text()
jobs.append(('rust',['sh','-c','node packaging/build-icons.mjs && cargo fmt --check --manifest-path desktop/src-tauri/Cargo.toml && cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml'],ROOT,environment))
jobs.append(('native-sessions',['sh','-c','python3 device/ios/tests/check-session.py && python3 device/ios/tests/check-native-identity.py && node --test device/harmony/tests/*.test.mjs'],ROOT,environment))
jobs.append(('ios-native-act',['python3','device/ios/tests/check-native-act.py'],ROOT,environment))
jobs.append(('ios-read-diagnostics',['python3','device/ios/tests/check-read-diagnostics.py'],ROOT,environment))
jobs.append(('ios-schema-validator',['python3','device/ios/tests/check-schema-validator.py'],ROOT,environment))
jobs.append(('native-read-lifetime',['python3','device/ios/tests/check-read-lifetime.py'],ROOT,environment))
# Engine integration tests execute the real built SDK. Never race a dist rewrite.
results.append(run('worker',['npm','test'],ROOT/'worker'))
with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
 for result in pool.map(lambda job:run(*job),jobs):results.append(result)
if all(x['exitCode']==0 for x in results):
 results.append(run('studio-binaries-idle',['python3','packaging/local_signing.py','--check-idle','--binaries',str(ROOT/'dist')]))
 if results[-1]['exitCode']==0:
  results.append(run('studio-binaries',['sh','-c','mkdir -p ../dist && go build -o ../dist/vilox-engine ./cmd/vilox-engine && go build -o ../dist/vilox ./cmd/vilox && go build -o ../dist/vilox-ui-bridge ./cmd/vilox-ui-bridge'],ROOT/'engine'))
 if results[-1]['exitCode']==0 and args.sign_identity:
  results.append(run('studio-signing',['python3','packaging/local_signing.py','--identity',args.sign_identity,'--binaries',str(ROOT/'dist')]))
 if results[-1]['exitCode']==0:
  for name,script in [('end-to-end','smoke.py'),('parallel-cancel','parallel-cancel.py')]:results.append(run(name,['python3','scripts/'+script]))
if args.native_builds:
 native=[('android-lab',[str(ROOT/'.toolchains/gradle-8.13/bin/gradle'),'-p','lab/app/android',':app:assembleDebug','--no-daemon'],ROOT,None),('android',[str(ROOT/'.toolchains/gradle-8.13/bin/gradle'),'-p','device/android',':app:testDebugUnitTest',':app:assembleDebug','--no-daemon'],ROOT,None),('ios',['xcodebuild','-project','device/ios/Vilox.xcodeproj','-scheme','ViloxAutomation','-sdk','iphonesimulator','-destination','generic/platform=iOS Simulator','-derivedDataPath','.checks/ios-derived','CODE_SIGNING_ALLOWED=YES','CODE_SIGNING_REQUIRED=YES','CODE_SIGN_STYLE=Manual','CODE_SIGN_IDENTITY=-','DEVELOPMENT_TEAM=','build-for-testing'],ROOT,None),('ios-lab',['xcodebuild','-project','lab/app/ios/ViloxLab.xcodeproj','-scheme','ViloxLab','-sdk','iphonesimulator','-destination','generic/platform=iOS Simulator','-derivedDataPath','.checks/ios-lab-derived','CODE_SIGNING_ALLOWED=YES','CODE_SIGNING_REQUIRED=YES','CODE_SIGN_STYLE=Manual','CODE_SIGN_IDENTITY=-','DEVELOPMENT_TEAM=','build'],ROOT,None),('harmony-status',['python3','scripts/build-harmony.py','--target','default','--check-bridge'],ROOT,None),('harmony-runner',['python3','scripts/build-harmony.py','--target','ohosTest','--check-bridge'],ROOT,None),('harmony-lab',['python3','scripts/build-harmony.py','--project','lab/app/harmony','--target','default'],ROOT,None)]
 # Do not overlap SDK builds against the same project outputs.
 for job in native:results.append(run(*job))
raise SystemExit(finish())
