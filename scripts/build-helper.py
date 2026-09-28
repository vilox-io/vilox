#!/usr/bin/env python3
"""Build a minimal Android APK using installed SDK tools; no Gradle downloads."""
import os, pathlib, subprocess, zipfile, hashlib, json
root=pathlib.Path(__file__).resolve().parents[1]
sdk=pathlib.Path(os.environ.get('ANDROID_SDK_ROOT',str(pathlib.Path.home()/'Android/sdk')))
java=pathlib.Path(os.environ.get('JAVA_HOME') or subprocess.check_output(['/usr/libexec/java_home'],text=True).strip())
bt=sdk/'build-tools/35.0.0';android=sdk/'platforms/android-35/android.jar'
out=root/'android-helper/build';out.mkdir(parents=True,exist_ok=True)
classes=out/'classes';classes.mkdir(exist_ok=True)
for old in classes.rglob('*.class'):old.unlink()
def run(args):subprocess.run([str(a) for a in args],check=True,cwd=root,env={**os.environ,'JAVA_HOME':str(java)})
run([bt/'aapt2','compile','--dir',root/'android-helper/res','-o',out/'resources.zip'])
run([bt/'aapt2','link','-o',out/'base.apk','-I',android,'--manifest',root/'android-helper/AndroidManifest.xml',out/'resources.zip'])
run([java/'bin/javac','-encoding','UTF-8','-source','11','-target','11','-classpath',android,'-d',classes,*sorted((root/'android-helper/src').rglob('*.java')),*sorted((root/'agents/android/src').rglob('*.java'))])
run([java/'bin/java','-cp',bt/'lib/d8.jar','com.android.tools.r8.D8','--min-api','29','--lib',android,'--output',out,*classes.rglob('*.class')])
# Keep identical source builds byte-identical; timestamps must not force phone updates.
with zipfile.ZipFile(out/'base.apk','a') as z:
 entry=zipfile.ZipInfo('classes.dex',date_time=(1980,1,1,0,0,0))
 z.writestr(entry,(out/'classes.dex').read_bytes())
run([bt/'zipalign','-f','4',out/'base.apk',out/'aligned.apk'])
key=out/'development.keystore'
if not key.exists():
 run([java/'bin/keytool','-genkeypair','-keystore',key,'-storepass','android','-keypass','android','-alias','mtest-development','-keyalg','RSA','-keysize','2048','-validity','3650','-dname','CN=MTest Development'])
 key.chmod(0o600)
# Public development signing password, never a user's credential.
bin_dir=root/'bin';bin_dir.mkdir(exist_ok=True);apk=bin_dir/'mtest-helper.apk'
run([bt/'apksigner','sign','--ks',key,'--ks-key-alias','mtest-development','--ks-pass','pass:android','--key-pass','pass:android','--out',apk,out/'aligned.apk'])
run([bt/'apksigner','verify',apk])
helper_sources=sorted((root/'android-helper').rglob('*'))+sorted((root/'agents/android').rglob('*'))
record={'package':'dev.mtest.helper','version':'0.1.0','protocol':1,'collectorRevision':10,'sha256':hashlib.sha256(apk.read_bytes()).hexdigest(),'bytes':apk.stat().st_size,'signing':'development, not release-distribution signing','sourceFiles':{str(p.relative_to(root)):hashlib.sha256(p.read_bytes()).hexdigest() for p in helper_sources if p.is_file() and 'build' not in p.relative_to(root).parts}}
(bin_dir/'mtest-helper.json').write_text(json.dumps(record,indent=2)+'\n')
print(json.dumps({k:v for k,v in record.items() if k!='sourceFiles'}))
