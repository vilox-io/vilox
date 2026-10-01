import test from 'node:test';import assert from 'node:assert/strict';
import {AndroidDriver} from '../devices.js';
const device={id:'fake',name:'test',platform:'android',kind:'simulator',status:'device'} as const;
test('Android records effective global font and ordered locales, not absent setting overrides',async()=>{
 const driver=new AndroidDriver(device);const commands:string[]=[];
 driver.shell=async args=>{commands.push(args.join(' '));return Buffer.from(args.join(' ')==='dumpsys window'?'  mGlobalConfiguration={1.15 310mcc260mnc [en_US,zh_CN] ldltr 420dpi winConfig={}}':'valid')};
 const context=await driver.runtimeContext();assert.equal(context.font,'1.15');assert.equal(context.locale,'en_US,zh_CN');assert.equal(commands.length,5);assert.ok(!commands.some(c=>c.includes('persist.sys.locale')||c.includes('font_scale')));
});
test('unknown or failed effective configurations remain missing rather than becoming defaults',async()=>{
 for(const dump of ['', 'permission denied', 'mGlobalConfiguration={0.0 310mcc []}', 'mGlobalConfiguration={unknown [en_US]}']){
  const driver=new AndroidDriver(device);driver.shell=async args=>Buffer.from(args.join(' ')==='dumpsys window'?dump:'null');
  const context=await driver.runtimeContext();assert.equal(context.font,null);assert.equal(context.os,null);
 }
 const driver=new AndroidDriver(device);driver.shell=async()=>{throw Error('offline')};const context=await driver.runtimeContext();assert.equal(context.font,null);assert.equal(context.locale,null);
});

test('target app locale overrides are captured and unknown responses stay incomplete',async()=>{
 for(const [output,expected] of [['Locales for tv.danmaku.bili for user 0 are [en]','en'],['Locales for tv.danmaku.bili for user 0 are []','system'],['Locales for other.app for user 0 are [zh] ',null],['Unknown command: get-app-locales',null]] as const){
  const driver=new AndroidDriver(device);driver.shell=async args=>Buffer.from(args[0]==='cmd'&&args[1]==='locale'?output:'');
  assert.equal((await driver.runtimeContext('tv.danmaku.bili')).appLocale,expected);
 }
});
