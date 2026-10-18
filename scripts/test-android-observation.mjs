import {mkdtemp,rm} from 'node:fs/promises';
import {spawnSync} from 'node:child_process';
import os from 'node:os';
import path from 'node:path';

const output=await mkdtemp(path.join(os.tmpdir(),'vilox-native-observation-'));
const javaTool=name=>process.env.JAVA_HOME?path.join(process.env.JAVA_HOME,'bin',name):name;
function run(file,args){const result=spawnSync(file,args,{stdio:'inherit'});if(result.error)throw result.error;if(result.status!==0)throw Error(`${file} exited with ${result.status}`);}
try{
  run(javaTool('javac'),['-encoding','UTF-8','-d',output,'android-helper/src/dev/vilox/helper/SnapshotAcquisition.java','android-helper/test/dev/vilox/helper/SnapshotAcquisitionTest.java']);
  run(javaTool('java'),['-cp',output,'dev.vilox.helper.SnapshotAcquisitionTest']);
  run(javaTool('javac'),['-encoding','UTF-8','-d',output,'android-helper/src/dev/vilox/helper/RequestSettlement.java','android-helper/test/dev/vilox/helper/RequestSettlementTest.java']);
  run(javaTool('java'),['-cp',output,'dev.vilox.helper.RequestSettlementTest']);
  run(javaTool('javac'),['-encoding','UTF-8','-d',output,'android-helper/src/dev/vilox/helper/RunSession.java','android-helper/test/dev/vilox/helper/RunSessionTest.java']);
  run(javaTool('java'),['-cp',output,'dev.vilox.helper.RunSessionTest']);
  run(javaTool('javac'),['-encoding','UTF-8','-d',output,'android-helper/src/dev/vilox/helper/RunPresentation.java','android-helper/test/dev/vilox/helper/RunPresentationTest.java']);
  run(javaTool('java'),['-cp',output,'dev.vilox.helper.RunPresentationTest']);
}finally{await rm(output,{recursive:true,force:true});}
