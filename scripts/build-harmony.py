#!/usr/bin/env python3
"""Build an unsigned local HAP with the installed official DevEco SDK; no device commands."""
from pathlib import Path
import argparse,hashlib,json,os,subprocess,tempfile,zipfile
ROOT=Path(__file__).resolve().parent.parent
parser=argparse.ArgumentParser();parser.add_argument('--project',default='device/harmony',choices=['device/harmony','fixtures/harmony']);parser.add_argument('--target',default='default',choices=['default','ohosTest']);parser.add_argument('--deveco',default='/Applications/DevEco-Studio.app/Contents')
bridge=parser.add_mutually_exclusive_group();bridge.add_argument('--bridge-only',action='store_true',help='generate both official UiTest bridge ABIs without building a HAP');bridge.add_argument('--check-bridge',action='store_true',help='require byte-identical existing bridge ABIs without changing source before building a HAP');args=parser.parse_args()
if args.project!='device/harmony' and (args.bridge_only or args.check_bridge):parser.error('UiTest bridge options require device/harmony')
devecoRoot=Path(args.deveco);project=ROOT/args.project
node=devecoRoot/'tools/node';environment={**os.environ,'NODE_HOME':str(node),'DEVECO_SDK_HOME':str(devecoRoot/'sdk'),'PATH':str(node/'bin')+os.pathsep+os.environ.get('PATH','')}
(ROOT/'.checks').mkdir(exist_ok=True);log=ROOT/'.checks'/('harmony-'+args.project.replace('/','-')+'-'+args.target+'.log')
if args.project == 'device/harmony':
 manifest=json.loads((ROOT/'contracts/generated/native-source-manifest.json').read_text())
 source=manifest['harmony']['sourceHash']
 if len(source)!=64 or any(c not in '0123456789abcdef' for c in source): raise SystemExit('Invalid native source identity')
 native=devecoRoot/'sdk/default/openharmony/native'
 for architecture,compiler in [('arm64','aarch64'),('x86_64','x86_64')]:
  destination=project/('entry/src/main/resources/rawfile/vilox-uitest-bridge-'+architecture+'.so')
  destination.parent.mkdir(parents=True,exist_ok=True)
  descriptor,temporary=tempfile.mkstemp(prefix='vilox-uitest-',suffix='.so',dir=ROOT/'.checks');os.close(descriptor)
  try:
   subprocess.run([str(native/('llvm/bin/'+compiler+'-unknown-linux-ohos-clang++')),'--sysroot='+str(native/'sysroot'),'-std=c++17','-shared','-fPIC','-static-libstdc++','-O2','-Wall','-Wextra','-Werror','-DVILOX_NATIVE_SOURCE_SHA256="'+source+'"',str(project/'uitest/uitest_bridge.cpp'),'-lhilog_ndk.z','-o',temporary],check=True)
   candidate=Path(temporary)
   matches=destination.is_file() and not destination.is_symlink() and hashlib.sha256(candidate.read_bytes()).digest()==hashlib.sha256(destination.read_bytes()).digest()
   if args.check_bridge:
    if not matches:raise SystemExit('Frozen Harmony UiTest bridge differs: '+architecture)
   elif not matches:os.replace(candidate,destination)
  finally:
   Path(temporary).unlink(missing_ok=True)
if args.bridge_only:print('Harmony UiTest bridge material generated');raise SystemExit(0)
with log.open('wb') as out:
 result=subprocess.run([str(devecoRoot/'tools/hvigor/bin/hvigorw'),'--mode','module','-p','product=default','-p','module=entry@'+args.target,'assembleHap','--no-incremental','--no-daemon'],cwd=project,env=environment,stdout=out,stderr=subprocess.STDOUT)
if result.returncode == 0 and args.project == 'device/harmony':
 artifact=project/('entry/build/default/outputs/'+args.target+'/entry-'+args.target+'-unsigned.hap')
 with zipfile.ZipFile(artifact) as archive:
  code=archive.read('ets/modules.abc')
  schema=json.loads((ROOT/'contracts/generated/manifest.json').read_text())['schemaHash']
  if source.encode() not in code or schema.encode() not in code: raise SystemExit('Built Harmony bytecode has stale native source/schema identity')
print(str(log));raise SystemExit(result.returncode)
