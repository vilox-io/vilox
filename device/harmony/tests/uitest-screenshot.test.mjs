import {test} from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFileSync, spawnSync} from 'node:child_process';
import {createUiTestSDKTestInclude} from './uitest-host-log-stub.mjs';

test('production screenshot uses one anonymous CLOEXEC fd, fixed diagnostics and exactly one close',t=>{
  const source=fs.readFileSync(new URL('../uitest/uitest_bridge.cpp',import.meta.url),'utf8');
  assert.doesNotMatch(source,/\b(?:mkstemp|unlink)\s*\(/,'screenshot storage must not depend on creating or removing a directory entry');
  const directory=fs.mkdtempSync(path.join(os.tmpdir(),'vilox-uitest-screenshot-'));
  try {
    const binary=path.join(directory,'screenshot');
    const include=createUiTestSDKTestInclude(directory);
    execFileSync('clang++',['-std=c++17','-Wall','-Wextra','-Werror','-pthread','-I',include,'-DVILOX_NATIVE_SOURCE_SHA256="'+'a'.repeat(64)+'"',fileURLToPath(new URL('./uitest_bridge_screenshot.cpp',import.meta.url)),'-o',binary],{timeout:30000});
    const result=spawnSync(binary,[directory],{timeout:10000,encoding:'utf8'});
    assert.equal(result.status,0,result.stderr);
    assert.equal(result.signal,null);
    assert.equal(result.stderr,'','diagnostics escaped the scoped test capture');
    assert.match(result.stdout,/production Screenshot: .*checks passed; no device execution/);
    t.diagnostic(result.stdout.trim());
    assert.deepEqual(fs.readdirSync(directory).sort(),['include','screenshot'],'a screenshot file survived');
  } finally {fs.rmSync(directory,{recursive:true,force:true});}
});
