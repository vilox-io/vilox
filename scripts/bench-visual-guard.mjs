// Read-only CPU comparison on saved PNG evidence; never controls a device.
import fs from 'node:fs/promises';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {createHash} from 'node:crypto';
import assert from 'node:assert/strict';
import {sameTargetRegion as current} from '../packages/device/dist/pixels.js';

const options=new Map();
for(let index=2;index<process.argv.length;index+=2){
 const name=process.argv[index],value=process.argv[index+1];
 if(!['--samples','--baseline','--output'].includes(name)||!value||options.has(name))throw Error('Use --samples manifest.json --baseline pixels-before.mjs --output report.json');
 options.set(name,value);
}
if(options.size!==3)throw Error('Use --samples manifest.json --baseline pixels-before.mjs --output report.json');
const {sameTargetRegion:baseline}=await import(pathToFileURL(path.resolve(options.get('--baseline'))).href);
const samples=JSON.parse(await fs.readFile(options.get('--samples'),'utf8'));
assert.ok(Array.isArray(samples)&&samples.length>0);
const images=await Promise.all(samples.map(sample=>fs.readFile(sample.path)));
const iterations=5,results=[];
for(const [index,before] of images.entries()){
 const after=images[(index+1)%images.length];
 for(const mode of ['identical','successive']){
  const second=mode==='identical'?Buffer.from(before):after;
  const expected=baseline(before,second,.5,.5);assert.equal(current(before,second,.5,.5),expected);
  const times={baseline:[],current:[]};
  for(let attempt=0;attempt<iterations;attempt++){
   const order=attempt%2?['current','baseline']:['baseline','current'];
   for(const version of order){
    const start=performance.now(),result=(version==='baseline'?baseline:current)(before,second,.5,.5);
    times[version].push(performance.now()-start);assert.equal(result,expected);
   }
  }
  results.push({index,mode,width:before.readUInt32BE(16),height:before.readUInt32BE(20),matched:expected,beforeSha256:createHash('sha256').update(before).digest('hex'),afterSha256:createHash('sha256').update(second).digest('hex'),times});
 }
}
const percentile=(values,q)=>[...values].sort((a,b)=>a-b)[Math.ceil(values.length*q)-1];
const stats=values=>({samples:values.length,p50Ms:percentile(values,.5),p95Ms:percentile(values,.95)});
const summary={};
for(const mode of ['identical','successive']){
 const rows=results.filter(result=>result.mode===mode),before=stats(rows.flatMap(row=>row.times.baseline)),after=stats(rows.flatMap(row=>row.times.current));
 summary[mode]={baseline:before,current:after,p50ReductionPercent:100*(1-after.p50Ms/before.p50Ms)};
}
const report={scope:'Local CPU benchmark on retained real screenshots; no new device, model or end-to-end latency claim',iterations,images:images.length,allResultsMatchBaseline:true,summary,results};
await fs.writeFile(options.get('--output'),JSON.stringify(report,null,2)+'\n');
console.log(JSON.stringify({images:report.images,allResultsMatchBaseline:true,summary}));
