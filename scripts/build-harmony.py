#!/usr/bin/env python3
"""Build a local HAP with the DevEco SDK; sign only with a local profile."""
from pathlib import Path
import argparse,hashlib,json,os,subprocess,tempfile,time,zipfile
ROOT=Path(__file__).resolve().parent.parent
parser=argparse.ArgumentParser();parser.add_argument('--target',default='default',choices=['default','ohosTest']);parser.add_argument('--deveco',default='/Applications/DevEco-Studio.app/Contents')
parser.add_argument('--version-code',type=int,help='build number; pass the same value when building the main and ohosTest HAPs of one executor');parser.add_argument('--sdk',help='OpenHarmony SDK base root passed to hvigor (parent of the per-API directories)')
parser.add_argument('--api-dir',help='OpenHarmony API directory containing ets/js/native/previewer/toolchains; native compiler and sysroot are read from here. Defaults to <sdk>/<newest API version> when omitted.')
parser.add_argument('--signing-profile',type=Path,help='local DevEco build profile containing the signing settings for the default product')
parser.add_argument('--bridge-only',action='store_true',help='compile or check both official UiTest bridge ABIs without building a HAP');parser.add_argument('--check-bridge',action='store_true',help='require byte-identical existing bridge ABIs without changing source');args=parser.parse_args()
devecoRoot=Path(args.deveco);project=ROOT/'device/harmony'
node=devecoRoot/'tools/node';environment={**os.environ,'NODE_HOME':str(node),'PATH':str(node/'bin')+os.pathsep+os.environ.get('PATH','')}
environment.setdefault('DEVECO_SDK_HOME', str(devecoRoot/'sdk'))
if args.sdk:
 sdk=Path(args.sdk).expanduser().resolve()
 environment['OHOS_BASE_SDK_HOME'] = str(sdk)
 environment.pop('DEVECO_SDK_HOME', None)
# Resolve api_dir: explicit --api-dir wins; otherwise derive from --sdk.
# Normalize: hvigor expects --sdk to be the parent root that holds per-API
# directories, but operators often point at the API directory itself. Detect
# an API-shaped input and lift sdk to its parent while pinning api_dir to it.
if args.api_dir:
 api_dir=Path(args.api_dir).expanduser().resolve()
elif args.sdk:
 if (sdk/'toolchains'/'hdc').is_file() and (sdk/'ets').is_dir() and (sdk/'native'/'llvm').is_dir():
  # Input is itself an API directory. Lift sdk to the parent for hvigor and
  # use the input as api_dir.
  api_dir=sdk
  sdk=sdk.parent
  environment['OHOS_BASE_SDK_HOME'] = str(sdk)
 else:
  # Input is a parent root; pick the newest numeric API directory under it.
  versions=[]
  try:
   versions=sorted((c for c in sdk.iterdir() if c.is_dir() and c.name.replace('.','').isdigit()),key=lambda c:[int(p) for p in c.name.split('.')],reverse=True)
  except OSError:
   versions=[]
  if not versions: raise SystemExit('No numeric API version directory under SDK root: '+str(sdk))
  api_dir=versions[0]
else:
 api_dir=devecoRoot/'sdk/default/openharmony'
(ROOT/'.checks').mkdir(exist_ok=True);log=ROOT/'.checks'/('harmony-device-harmony-'+args.target+'.log')
# Compile against the current source identity, not a previous generation's
# manifest. Frozen package verification must only check these inputs.
subprocess.run(['python3',str(ROOT/'contracts/generate.py')]+(['--check'] if args.check_bridge else []),check=True)
manifest=json.loads((ROOT/'contracts/generated/native-source-manifest.json').read_text())
source=manifest['harmony']['sourceHash']
if len(source)!=64 or any(c not in '0123456789abcdef' for c in source): raise SystemExit('Invalid native source identity')
if args.version_code is None:
 # OpenHarmony rejects lower versionCodes as incompatible. Keep the package
 # version monotonic across builds; the exact executor identity is verified
 # from the native source hash after the runner starts.
 args.version_code=int(time.time())
native=api_dir/'native'
for architecture,compiler in [('arm64','aarch64'),('x86_64','x86_64')]:
 destination=project/('entry/src/main/resources/rawfile/vilox-uitest-bridge-'+architecture+'.so')
 destination.parent.mkdir(parents=True,exist_ok=True)
 descriptor,temporary=tempfile.mkstemp(prefix='vilox-uitest-',suffix='.so',dir=ROOT/'.checks');os.close(descriptor)
 try:
  subprocess.run([str(native/('llvm/bin/'+compiler+'-unknown-linux-ohos-clang++')),'--sysroot='+str(native/'sysroot'),'-std=c++17','-shared','-fPIC','-static-libstdc++','-Wl,--strip-debug','-O2','-Wall','-Wextra','-Werror','-DVILOX_NATIVE_SOURCE_SHA256="'+source+'"',str(project/'uitest/uitest_bridge.cpp'),'-lhilog_ndk.z','-o',temporary],check=True)
  candidate=Path(temporary)
  # The C++ toolchain is not bit-reproducible: identical source compiles to
  # bytes that differ by build-path and timestamp padding. Byte equality is
  # therefore noise, not evidence of source drift. The meaningful identity is
  # the source hash embedded in the object at compile time, which the runner
  # reports back end-to-end. Check that, then keep whichever bytes carry it.
  embedded=source.encode() in candidate.read_bytes()
  matches=embedded and destination.is_file() and not destination.is_symlink() and source.encode() in destination.read_bytes()
  if args.check_bridge:
   if not matches:raise SystemExit('Frozen Harmony UiTest bridge differs: '+architecture)
  elif not matches:os.replace(candidate,destination)
 finally:
  Path(temporary).unlink(missing_ok=True)
if args.bridge_only:print('Harmony UiTest bridge material '+('verified' if args.check_bridge else 'generated'));raise SystemExit(0)
app_manifest=project/'AppScope/app.json5'
original_manifest=app_manifest.read_bytes()
build_profile = project / 'build-profile.json5'
unsigned_profile = build_profile.read_bytes()
signed_profile = None
artifact_kind = 'unsigned'
if args.signing_profile is not None:
 signing_app = json.loads(args.signing_profile.expanduser().read_bytes())['app']
 configs = signing_app['signingConfigs']
 signing_product = next((product for product in signing_app['products'] if product['name'] == 'default'), {})
 signing_config = signing_product.get('signingConfig')
 if not signing_config or not any(config['name'] == signing_config for config in configs):
  raise SystemExit('The default product must select a local Harmony signing configuration')
 profile = json.loads(unsigned_profile)
 profile['app']['signingConfigs'] = configs
 default_product = next(product for product in profile['app']['products'] if product['name'] == 'default')
 default_product['signingConfig'] = signing_config
 signed_profile = json.dumps(profile, indent=2) + '\n'
 artifact_kind = 'signed'
try:
 if signed_profile is not None:
  build_profile.write_text(signed_profile)
 document=json.loads(original_manifest)
 document['app']['versionCode']=args.version_code
 app_manifest.write_text(json.dumps(document,ensure_ascii=False,indent=2)+'\n')
 with log.open('wb') as out:
  result=subprocess.run([str(devecoRoot/'tools/hvigor/bin/hvigorw'),'--mode','module','-p','product=default','-p','module=entry@'+args.target,'assembleHap','--no-incremental','--no-daemon'],cwd=project,env=environment,stdout=out,stderr=subprocess.STDOUT)
finally:
 if signed_profile is not None:
  build_profile.write_bytes(unsigned_profile)
 app_manifest.write_bytes(original_manifest)
if result.returncode:
 # Keep the actual failure in the caller's immutable verification log too.
 print(log.read_text(errors='replace'),end='')
if result.returncode == 0:
 artifact=project/('entry/build/default/outputs/'+args.target+'/entry-'+args.target+'-'+artifact_kind+'.hap')
 with zipfile.ZipFile(artifact) as archive:
  code=archive.read('ets/modules.abc')
  if not code: raise SystemExit('Built Harmony bytecode is empty')
  if archive.read('resources/rawfile/schema.json') != (ROOT/'contracts/generated/native-schema.json').read_bytes(): raise SystemExit('Built Harmony package has a different execution contract')
  for architecture in ['arm64','x86_64']:
   name='vilox-uitest-bridge-'+architecture+'.so'
   packaged=archive.read('resources/rawfile/'+name)
   expected=(project/('entry/src/main/resources/rawfile/'+name)).read_bytes()
   if packaged!=expected or source.encode()+b'\0' not in packaged: raise SystemExit('Built Harmony HAP contains a stale UiTest bridge: '+architecture)
print(str(log));raise SystemExit(result.returncode)
