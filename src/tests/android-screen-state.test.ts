import test from 'node:test';import assert from 'node:assert/strict';import {androidScreenState} from '../../packages/device/dist/screen-state.js';import {AndroidDriver} from '../devices.js';
test('lock state is explicit; unknown policy is never treated as unlocked',()=>{assert.equal(androidScreenState('KeyguardServiceDelegate\n showing=true\n mIsShowing=true').locked,true);assert.equal(androidScreenState(' showing=false\n mIsShowing=false').locked,false);assert.throws(()=>androidScreenState('unrecognized'),/无法确认/);});
test('a locked device is not launched, traversed, or screenshotted',async()=>{
 const driver=new AndroidDriver({id:'locked',name:'fixture',platform:'android',kind:'physical',status:'device'});const calls:string[][]=[];driver.shell=async args=>{calls.push(args);if(args.join(' ')==='dumpsys window policy')return Buffer.from(' showing=true');throw Error('unexpected command')};driver.adb=async()=>{throw Error('screenshot must not run')};await assert.rejects(driver.launch('app.test',true),/已锁屏/);await assert.rejects(driver.observe({screenshot:true}),/已锁屏/);assert.ok(calls.every(c=>c.join(' ')==='dumpsys window policy'));
});
test('recording refuses a locked or unknown screen before starting capture',async()=>{
 for(const policy of [' showing=true','unknown']){
  const driver=new AndroidDriver({id:'locked',name:'fixture',platform:'android',kind:'simulator',status:'device'});
  driver.shell=async()=>Buffer.from(policy);
  const sink={file:()=>{throw Error('capture must not start')},blob:async()=>{throw Error('capture must not write')},event:async()=>{throw Error('capture must not start')}};
  await assert.rejects(driver.startCapture(sink,'locked-run'),/已锁屏|无法确认/);
 }
});
