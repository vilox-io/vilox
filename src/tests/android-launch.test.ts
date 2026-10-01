import test from 'node:test';import assert from 'node:assert/strict';
import {AndroidDriver} from '../devices.js';
import {androidLaunchWindowState} from '../../packages/device/dist/android-launch.js';
import {ObservationUnavailableError} from '../../packages/device/dist/errors.js';
const app='app.test';
const focused=`  Window #0 Window{abc u0 app.test/.Main}:\n    mOwnerUid=10194 package=app.test appop=NONE\n    mHasSurface=true isReadyForDisplay()=true\n    mDrawState=HAS_DRAWN\n    mEnterAnimationPending=false\n    isVisible=true\n`;
const dump=(body=focused)=>`  mCurrentFocus=Window{abc u0 app.test/.Main}\nWINDOW MANAGER WINDOWS (dumpsys window windows)\n${body}`;
test('launch readiness requires a drawn focused app window and no owned startup animation',()=>{
 assert.equal(androidLaunchWindowState(dump(),app),'ready');
 assert.equal(androidLaunchWindowState(dump(focused+'    mAnimationType=starting_reveal\n'),app),'pending');
 const splash='  Window #1 Window{splash u0 Splash Screen app.test EXITING}:\n    mOwnerUid=10194 package=app.test appop=NONE\n    mAnimationType=window_animation\n    mAnimatingExit=true\n';
 assert.equal(androidLaunchWindowState(dump(focused+splash),app),'pending');
 assert.equal(androidLaunchWindowState(dump(focused+splash.replace('package=app.test','package=app.test.other')),app),'ready');
 assert.equal(androidLaunchWindowState(dump(focused+splash.replace('mAnimationType=window_animation','').replace('mAnimatingExit=true','mAnimatingExit=false')),app),'ready');
 assert.equal(androidLaunchWindowState(dump().replace('mEnterAnimationPending=false','mEnterAnimationPending=true'),app),'pending');
});
test('incomplete or foreign window evidence cannot prove launch readiness',()=>{
 for(const raw of ['',dump().replace('mCurrentFocus','missing'),dump().replace('WINDOW MANAGER WINDOWS (dumpsys window windows)','missing'),dump().replace('mHasSurface=true','mHasSurface=false'),dump().replace('mDrawState=HAS_DRAWN','mDrawState=DRAW_PENDING'),dump().replace('isVisible=true','isVisible=false'),dump().replace('package=app.test','package=app.test.other')])assert.equal(androidLaunchWindowState(raw,app),'unavailable');
 assert.equal(androidLaunchWindowState(dump().replace('mCurrentFocus=Window{abc u0 app.test/','mCurrentFocus=Window{abc u0 other.app/'),app),'pending');
});
test('post-launch observations wait on window evidence before any semantic tree read',async()=>{
 const driver=new AndroidDriver({id:'fixture',name:'fixture',platform:'android',kind:'simulator',status:'device'});driver.screenState=async()=>({locked:false});
 let ready=false,windowReads=0,treeReads=0,starts=0;
 driver.shell=async args=>{
  if(args[0]==='am'&&args[1]==='get-current-user')return Buffer.from('0');
  if(args[0]==='cmd')return Buffer.from(app+'/.Main');
  if(args[0]==='am'&&args[1]==='start'){starts++;return Buffer.from('Status: ok');}
  if(args[0]==='dumpsys'){windowReads++;return Buffer.from(ready?dump():dump(focused+'    mAnimationType=starting_reveal\n'));}
  return Buffer.alloc(0);
 };
 (driver as any).treeReader.read=async()=>{treeReads++;return{raw:'{}',format:'json',source:'fixture',unlocked:true,elements:[],warnings:[],deviceState:{appId:app,width:100,height:200,rotation:0,snapshotId:'s',capturedAtMs:Date.now()}};};
 try{
  await driver.launch(app,true);await assert.rejects(driver.observe({screenshot:false}),ObservationUnavailableError);assert.equal(treeReads,0);assert.equal(starts,1);
  ready=true;const obs=await driver.observe({screenshot:false});assert.equal(obs.appId,app);assert.equal(treeReads,1);assert.ok(obs.timings?.launchWindowMs!==undefined);
  await driver.observe({screenshot:false});assert.equal(windowReads,2);assert.equal(treeReads,2);assert.equal(starts,1);
 }finally{await driver.close();}
});
