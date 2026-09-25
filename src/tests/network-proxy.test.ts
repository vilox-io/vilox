import test from 'node:test';
import assert from 'node:assert/strict';
import {parseMacSystemProxy} from '../network.js';

const config=`<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 10.0.0.0/8
    2 : *.local
  }
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSProxy : 127.0.0.1
  HTTPSPort : 7897
  HTTPSEnable : 1
}`;

test('Mac network worker follows configured upstream proxy without overriding explicit environment',()=>{
 const result=parseMacSystemProxy(config,{});
 assert.equal(result.HTTPS_PROXY,'http://127.0.0.1:7897/');
 assert.equal(result.HTTP_PROXY,'http://127.0.0.1:7897/');
 assert.ok(result.NO_PROXY?.includes('10.0.0.0/8'));
 assert.ok(result.NO_PROXY?.includes('.local'));
 const explicit=parseMacSystemProxy(config,{HTTPS_PROXY:'http://custom:9000',NO_PROXY:'corp.local'});
 assert.equal(explicit.HTTPS_PROXY,undefined);
 assert.equal(explicit.HTTP_PROXY,'http://127.0.0.1:7897/');
 assert.equal(explicit.NO_PROXY,undefined);
});
