import assert from 'node:assert/strict';
import {test} from 'node:test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFileSync, spawnSync} from 'node:child_process';
import {createUiTestSDKTestInclude} from './uitest-host-log-stub.mjs';

test('production bridge initializes, closes and reopens its exact TCP port without stealing an active listener',t=>{
  const directory=fs.mkdtempSync(path.join(os.tmpdir(),'vilox-uitest-lifecycle-'));
  try {
    const binary=path.join(directory,'lifecycle');
    const include=createUiTestSDKTestInclude(directory);
    execFileSync('clang++',['-std=c++17','-Wall','-Wextra','-Werror','-pthread','-I',include,
      '-DVILOX_NATIVE_SOURCE_SHA256="'+'a'.repeat(64)+'"',fileURLToPath(new URL('./uitest_bridge_lifecycle.cpp',import.meta.url)),'-o',binary],{timeout:30000});
    const result=spawnSync(binary,[],{timeout:10000,encoding:'utf8'});
    assert.equal(result.status,0,result.stderr);
    assert.equal(result.signal,null);
    assert.equal(result.stderr,'','startup diagnostics escaped the scoped fixed-format sink');
    assert.match(result.stdout,/production OnInit\/OnRun: \d+ checks passed; real loopback TCP reopen, no device execution/);
    t.diagnostic(result.stdout.trim());
    assert.deepEqual(fs.readdirSync(directory).sort(),['include','lifecycle']);
  } finally {fs.rmSync(directory,{recursive:true,force:true});}
});
