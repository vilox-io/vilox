import {AndroidDriver} from '../dist/devices.js';import {mkdir,writeFile} from 'node:fs/promises';
const serial=process.env.MTEST_DEVICE;if(!serial)throw new Error('Set MTEST_DEVICE explicitly');
const driver=new AndroidDriver({id:serial,name:'Vivo acceptance',platform:'android',kind:'physical',status:'device'});
const results=[];
try{
 await driver.launch('tv.danmaku.bili');
 for(const screenshot of [false,true,false,true,false,true]){
  const start=performance.now();const o=await driver.observe({screenshot});
  const result={requestedScreenshot:screenshot,actualScreenshot:!!o.screenshot,appId:o.appId,source:o.treeSource,elements:o.elements.length,treeError:o.treeError,warnings:o.warnings,timings:o.timings,elapsedMs:Math.round(performance.now()-start)};
  results.push(result);console.log(JSON.stringify(result));
 }
 await mkdir('artifacts',{recursive:true});await writeFile('artifacts/observation-benchmark.json',JSON.stringify({device:serial,at:new Date().toISOString(),results},null,2));
}finally{await driver.close();}
