#!/usr/bin/env python3
"""Reproducible local acceptance only. Never discovers, installs or drives a physical device."""
from pathlib import Path
import argparse,concurrent.futures,hashlib,importlib.util,json,subprocess,tempfile,time
ROOT=Path(__file__).resolve().parent.parent
p=argparse.ArgumentParser();p.add_argument('--native-builds',action='store_true',help='moved to the vilox-device checkout');p.add_argument('--sign-identity',help='explicit local Apple identity for the newly built idle binaries');args=p.parse_args()
if args.native_builds:raise SystemExit('native executor builds moved to the vilox-device checkout; run its verification there')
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
# npm build rewrites the SDK/frontend used by a running local Engine.
# Reject before any build command.
results.append(run('runtime-idle',['python3','packaging/local_signing.py','--check-idle','--binaries',str(ROOT/'dist')]))
if results[-1]['exitCode']!=0:raise SystemExit(finish(blocked_before_build=True))
if before is None:before=source.manifest()
(OUT/'source-before.json').write_text(json.dumps(before,indent=2)+'\n')
# Process integration checks share this Mac with SDKs and simulators.
# Bound package concurrency instead of changing their production deadlines.
jobs=[('layout',['python3','scripts/check-layout.py'],ROOT,None),('contracts',['python3','contracts/generate.py','--check'],ROOT,None),('go-sdk',['sh','-c','GOWORK=off go mod tidy -diff && GOWORK=off go mod verify && GOWORK=off go build ./... && GOWORK=off go vet -p=2 ./...'],ROOT,None),('go-engine',['sh','-c','GOWORK=off go mod tidy -diff && GOWORK=off go mod verify && GOWORK=off go build ./... && GOWORK=off go vet -p=2 ./...'],ROOT/'engine',None),('web',['sh','-c','npm ci --ignore-scripts --no-audit --no-fund && npm run build'],ROOT/'studio',None)]
with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
 for result in pool.map(lambda job:run(*job),jobs):results.append(result)
results.append(run('sdk-consumer',['python3','scripts/check-sdk-consumer.py'],ROOT,None))
if all(x['exitCode']==0 for x in results):
 results.append(run('runtime-binaries-idle',['python3','packaging/local_signing.py','--check-idle','--binaries',str(ROOT/'dist')]))
 if results[-1]['exitCode']==0:
  results.append(run('runtime-binaries',['sh','-c','mkdir -p ../dist && go build -o ../dist/vilox-engine ./cmd/vilox-engine && go build -o ../dist/vilox ./cmd/vilox'],ROOT/'engine'))
 if results[-1]['exitCode']==0 and args.sign_identity:
  results.append(run('runtime-signing',['python3','packaging/local_signing.py','--identity',args.sign_identity,'--binaries',str(ROOT/'dist')]))
raise SystemExit(finish())
