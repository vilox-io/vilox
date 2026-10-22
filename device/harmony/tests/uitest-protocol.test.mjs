import {test} from 'node:test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFileSync} from 'node:child_process';
import {createUiTestSDKTestInclude} from './uitest-host-log-stub.mjs';
test('native bridge rejects foreign, malformed and smuggled requests before platform dispatch',()=>{
  const directory=fs.mkdtempSync(path.join(os.tmpdir(),'vilox-uitest-protocol-'));
  try {
    const binary=path.join(directory,'protocol');
    const include=createUiTestSDKTestInclude(directory);
    execFileSync('clang++',['-std=c++17','-Wall','-Wextra','-Werror','-pthread','-I',include,'-DVILOX_NATIVE_SOURCE_SHA256="'+'a'.repeat(64)+'"',fileURLToPath(new URL('./uitest_bridge_protocol.cpp',import.meta.url)),'-o',binary],{timeout:30000});
    execFileSync(binary,[],{timeout:10000});
  } finally {fs.rmSync(directory,{recursive:true,force:true});}
});
