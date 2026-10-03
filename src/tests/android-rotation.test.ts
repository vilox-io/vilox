import test from 'node:test';
import assert from 'node:assert/strict';
import {AndroidDriver} from '../devices.js';

async function observeWindow(dump:string){
 const driver=new AndroidDriver({id:'rotation-fixture',name:'isolated rotation fixture',platform:'android',kind:'simulator',status:'device'});
 const png=Buffer.alloc(24);Buffer.from('89504e470d0a1a0a','hex').copy(png);png.writeUInt32BE(100,16);png.writeUInt32BE(200,20);
 driver.adb=async args=>{if(args[0]==='forward'&&args[1]==='--list')return Buffer.alloc(0);assert.deepEqual(args,['exec-out','screencap','-p']);return png;};
 driver.shell=async args=>{assert.equal(args[0],'dumpsys');assert.equal(args[1],'window');return Buffer.from(args[2]==='policy'?'mIsShowing=false':dump);};
 try{return await driver.observe({screenshot:true,tree:false});}finally{await driver.close();}
}

test('standalone screenshots use live DisplayRotation and ignore historical config/task values',async()=>{
 for(const [value,expected] of [['ROTATION_90',1],['2',2]] as const){
  const observation=await observeWindow(`Display: mDisplayId=0\n cur=100x200\n DisplayRotation\n   mRotation=${value} mDeferredRotationPauseCount=0\n overrideConfig={winConfig={mRotation=ROTATION_0}}\n snapshot=TaskSnapshot{mRotation=3}\n mCurrentFocus=Window{a u0 app.fixture/Main}`);
  assert.equal(observation.rotation,expected);assert.equal(observation.appId,'app.fixture');assert.equal(observation.treeErrorCode,'SCREENSHOT_ONLY');
 }
});

test('missing or ambiguous current display state never inherits rotation from history',async()=>{
 for(const dump of ['cur=100x200\n snapshot=TaskSnapshot{mRotation=0}','cur=100x200\n mRotation=0\n mRotation=1','cur=100x200\ncur=200x100\n mRotation=0']){
  assert.equal((await observeWindow(dump)).rotation,undefined);
 }
});
