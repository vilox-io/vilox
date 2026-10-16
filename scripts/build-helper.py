#!/usr/bin/env python3
"""Build a minimal Android APK using installed SDK tools; no Gradle downloads."""
import os, pathlib, subprocess, zipfile, hashlib, json, argparse, re
parser=argparse.ArgumentParser()
parser.add_argument("--demo", action="store_true", help="Build the standalone Vilox Demo without device permissions")
parser.add_argument("--release", action="store_true", help="Use an existing publisher key; never create a release key")
parser.add_argument("--keystore", type=pathlib.Path)
parser.add_argument("--key-alias")
options=parser.parse_args();is_demo=options.demo
if options.release:
 if not options.keystore or not options.keystore.is_file() or not options.key_alias:
  parser.error('Release signing requires --keystore FILE --key-alias ALIAS')
 if not os.environ.get('VILOX_ANDROID_STORE_PASSWORD') or not os.environ.get('VILOX_ANDROID_KEY_PASSWORD'):
  parser.error('Release signing requires VILOX_ANDROID_STORE_PASSWORD and VILOX_ANDROID_KEY_PASSWORD in the environment')
elif options.keystore or options.key_alias:
 parser.error('--keystore and --key-alias require --release')
root=pathlib.Path(__file__).resolve().parents[1]
sdk=pathlib.Path(os.environ.get('ANDROID_SDK_ROOT',str(pathlib.Path.home()/'Android/sdk')))
java=pathlib.Path(os.environ.get('JAVA_HOME') or subprocess.check_output(['/usr/libexec/java_home'],text=True).strip())
bt=sdk/'build-tools/35.0.0';android=sdk/'platforms/android-35/android.jar'
source=root/('android-demo' if is_demo else 'android-helper')
out=source/'build';out.mkdir(parents=True,exist_ok=True)
classes=out/'classes';classes.mkdir(exist_ok=True)
for old in classes.rglob('*.class'):old.unlink()
def run(args):subprocess.run([str(a) for a in args],check=True,cwd=root,env={**os.environ,'JAVA_HOME':str(java)})
run([bt/'aapt2','compile','--dir',source/'res','-o',out/'resources.zip'])
run([bt/'aapt2','link','-o',out/'base.apk','-I',android,'--manifest',source/'AndroidManifest.xml',*(['-A',source/'assets'] if (source/'assets').exists() else []),out/'resources.zip'])
run([java/'bin/javac','-encoding','UTF-8','-source','11','-target','11','-classpath',android,'-d',classes,*sorted((source/'src').rglob('*.java')),*([] if is_demo else sorted((root/'agents/android/src').rglob('*.java')))])
run([java/'bin/java','-cp',bt/'lib/d8.jar','com.android.tools.r8.D8','--min-api','29','--lib',android,'--output',out,*classes.rglob('*.class')])
# Keep identical source builds byte-identical; timestamps must not force phone updates.
with zipfile.ZipFile(out/'base.apk','a') as z:
 entry=zipfile.ZipInfo('classes.dex',date_time=(1980,1,1,0,0,0))
 z.writestr(entry,(out/'classes.dex').read_bytes())
run([bt/'zipalign','-f','4',out/'base.apk',out/'aligned.apk'])
key=options.keystore.resolve() if options.release else out/'vilox-development.keystore'
if not options.release and not key.exists():
 run([java/'bin/keytool','-genkeypair','-keystore',key,'-storepass','android','-keypass','android','-alias','vilox-development','-keyalg','RSA','-keysize','2048','-validity','3650','-dname','CN=Vilox Development'])
 key.chmod(0o600)
# Public development signing password, never a user's credential.
bin_dir=root/'bin';bin_dir.mkdir(exist_ok=True);stem='vilox-demo' if is_demo else 'vilox-helper';apk=bin_dir/(stem+'.apk')
run([bt/'apksigner','sign','--ks',key,'--ks-key-alias',options.key_alias if options.release else 'vilox-development','--ks-pass','env:VILOX_ANDROID_STORE_PASSWORD' if options.release else 'pass:android','--key-pass','env:VILOX_ANDROID_KEY_PASSWORD' if options.release else 'pass:android','--out',apk,out/'aligned.apk'])
run([bt/'apksigner','verify',apk])
certificate_output=subprocess.check_output([str(bt/'apksigner'),'verify','--print-certs',str(apk)],text=True)
certificate_hash=re.search(r'Signer #1 certificate SHA-256 digest: ([a-fA-F0-9]{64})',certificate_output)
if not certificate_hash:raise RuntimeError('Cannot verify Android signing certificate')
helper_sources=sorted(source.rglob('*'))+([] if is_demo else sorted((root/'agents/android').rglob('*')))
collector_revision=None
if not is_demo:
 revisions=re.findall(r'\bCOLLECTOR_REVISION\s*=\s*(\d+)\s*;', (source/'src/dev/vilox/helper/TreeService.java').read_text())
 if len(revisions)!=1:raise RuntimeError('Expected exactly one TreeService collector revision constant')
 collector_revision=int(revisions[0])
manifest=(source/'AndroidManifest.xml').read_text()
native_version=re.search(r'android:versionName="([^"]+)"',manifest).group(1)
version_code=int(re.search(r'android:versionCode="(\d+)"',manifest).group(1))
record={'package':'dev.vilox.demo' if is_demo else 'dev.vilox.helper','version':native_version,'versionCode':version_code,'protocol':1,'collectorRevision':collector_revision,'sha256':hashlib.sha256(apk.read_bytes()).hexdigest(),'bytes':apk.stat().st_size,'signing':'release' if options.release else 'development, not release-distribution signing','signerSha256':certificate_hash.group(1).lower(),'sourceFiles':{str(p.relative_to(root)):hashlib.sha256(p.read_bytes()).hexdigest() for p in helper_sources if p.is_file() and 'build' not in p.relative_to(root).parts}}
if is_demo:
 record.pop('protocol');record.pop('collectorRevision')
(bin_dir/(stem+'.json')).write_text(json.dumps(record,indent=2)+'\n')
print(json.dumps({k:v for k,v in record.items() if k!='sourceFiles'}))
