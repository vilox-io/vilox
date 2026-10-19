#!/usr/bin/env python3
"""Build only the pinned Android server. Does not connect to a device."""
from pathlib import Path
import argparse,hashlib,json,shutil,subprocess
ROOT=Path(__file__).resolve().parent
parser=argparse.ArgumentParser();parser.add_argument('--gradle',required=True);parser.add_argument('--android-sdk',required=True);args=parser.parse_args()
subprocess.run(['python3',str(ROOT/'fetch.py')],check=True)
(ROOT/'source/local.properties').write_text('sdk.dir='+str(Path(args.android_sdk).resolve())+'\n')
subprocess.run([args.gradle,'-p',str(ROOT/'source'),':server:assembleRelease','--no-daemon'],check=True)
source=ROOT/'source/server/build/outputs/apk/release/server-release-unsigned.apk';(ROOT/'build').mkdir(exist_ok=True);shutil.copy2(source,ROOT/'build/scrcpy-server')
receipt={'version':'5.0.1','sourceCommit':'a60891aea193d92e7e5c3942700eca63f9d19a5f','artifactSha256':hashlib.file_digest(source.open('rb'),'sha256').hexdigest(),'deviceExecution':False}
(ROOT/'artifact.json').write_text(json.dumps(receipt,indent=2)+'\n')
print(json.dumps(receipt))
