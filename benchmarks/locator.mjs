import {performance} from 'node:perf_hooks';
import {inspectObservation,locate} from '@vilox/wright';

const elements=Array.from({length:10_000},(_,index)=>({
  id:`node-${index}`,text:index%10===0?`Row ${index}`:'',description:'',resourceId:`item-${index}`,
  className:index%10===0?'Row':'Text',role:index%10===0?'list':'text',clickable:false,
  parentId:index%10===0?undefined:`node-${index-index%10}`,bounds:[0,index*2,400,index*2+2],visible:true,
}));
const observation={id:'benchmark',deviceId:'benchmark',at:new Date().toISOString(),width:400,height:20_000,appId:'dev.vilox.benchmark',tree:'{}',elements};
const rounds=50,start=performance.now();for(let round=0;round<rounds;round++)locate(elements,{kind:'filter',locator:{role:'list'},hasText:'Row 9990'});const locateMs=performance.now()-start;
const codegenStart=performance.now(),candidates=inspectObservation(observation),codegenMs=performance.now()-codegenStart;
console.log(JSON.stringify({nodes:elements.length,rounds,locateMs:Number(locateMs.toFixed(2)),locateOpsPerSecond:Number((rounds/(locateMs/1000)).toFixed(1)),codegenCandidates:candidates.length,codegenMs:Number(codegenMs.toFixed(2))},null,2));
