import test from 'node:test';import assert from 'node:assert/strict';import {AndroidDriver} from '../devices.js';
const device={id:'fixture',name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'};
function unlockedDriver(){const driver=new AndroidDriver(device);driver.screenState=async()=>({locked:false});return driver;}
test('reuse leaves the foreground App and process untouched',async()=>{
 const driver=unlockedDriver(),calls:string[][]=[];driver.shell=async args=>{calls.push(args);return Buffer.from('mCurrentFocus=Window{123 u0 app.test/.Main}')};
 assert.deepEqual(await driver.launch('app.test',false),{mode:'reused'});assert.deepEqual(calls,[['dumpsys','window']]);
});
test('activation from another App does not force-stop; explicit restart still does',async()=>{
 for(const cold of [false,true]){const driver=unlockedDriver(),calls:string[][]=[];driver.shell=async args=>{calls.push(args);if(args[0]==='dumpsys')return Buffer.from('mCurrentFocus=Window{123 u0 other.app/.Main}');if(args[1]==='get-current-user')return Buffer.from('0');if(args[0]==='cmd')return Buffer.from('app.test/.Main');return Buffer.from('Status: ok');};
 assert.deepEqual(await driver.launch('app.test',cold),{mode:cold?'restarted':'activated'});assert.equal(calls.filter(c=>c.includes('force-stop')).length,cold?1:0);assert.equal(calls.filter(c=>c[0]==='am'&&c[1]==='start').length,1);}
});
