import test from 'node:test';
import assert from 'node:assert/strict';
import {AndroidDriver} from '../devices.js';

test('Android foreground diagnostics distinguish current process exits from historical records',async()=>{
 const now=Date.now(),since=new Date(now-10000).toISOString();
 const stamp=new Date(now-2000).toISOString().replace('T',' ').replace('Z','');
 const driver=new AndroidDriver({id:'fixture',name:'fixture',platform:'android',kind:'simulator',status:'device'});
 driver.shell=async args=>Buffer.from(args[0]==='date'?`${Math.floor(now/1000)}+0000`:
  args[1]==='window'?'mCurrentFocus=Window{abc u0 com.android.launcher/.Main}':
  `ACTIVITY MANAGER PROCESS EXIT INFO\n  package: tv.danmaku.bili\n    ApplicationExitInfo #0:\n      timestamp=2020-01-01 00:00:00.000 pid=1 realUid=1\n      process=tv.danmaku.bili reason=3 (LOW_MEMORY) subreason=0 (UNKNOWN) status=0\n    ApplicationExitInfo #1:\n      timestamp=${stamp} pid=42 realUid=1\n      process=tv.danmaku.bili reason=3 (LOW_MEMORY) subreason=0 (UNKNOWN) status=0`);
 const evidence=await driver.diagnoseForeground('tv.danmaku.bili',since);
 assert.equal(evidence.actualAppId,'com.android.launcher');
 assert.equal(evidence.exitInfoStatus,'matching_record');
 assert.deepEqual(evidence.processExits.map(exit=>exit.pid),[42]);
 assert.equal(evidence.processExits[0]?.reason,'LOW_MEMORY');
});
