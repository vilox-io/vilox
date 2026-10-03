import test from 'node:test';
import assert from 'node:assert/strict';
import {deflateSync} from 'node:zlib';
import {sameTargetRegion,findTargetRegion} from '@vela/device/integration';
import {patchScreenshot} from './support/visual-patch.js';

function screenshot(channels:3|4,filters:number[],change?:[number,number]){
 const width=103,height=107,stride=width*channels,pixels=Buffer.from(Array.from({length:stride*height},(_,i)=>(i*17+Math.floor(i/stride)*43)%256));
 if(change){const offset=change[1]*stride+change[0]*channels;pixels[offset]=pixels[offset]!^255;}
 const rows=Buffer.alloc((stride+1)*height);
 for(let y=0;y<height;y++){
  const filter=filters[y%filters.length]!;rows[y*(stride+1)]=filter;
  for(let x=0;x<stride;x++){
   const left=x>=channels?pixels[y*stride+x-channels]!:0,above=y?pixels[(y-1)*stride+x]!:0,upperLeft=y&&x>=channels?pixels[(y-1)*stride+x-channels]!:0;
   const distances=[Math.abs(above-upperLeft),Math.abs(left-upperLeft),Math.abs(left+above-2*upperLeft)];
   const nearest=distances.indexOf(Math.min(...distances));
   const predictor=[0,left,above,Math.floor((left+above)/2),[left,above,upperLeft][nearest]!][filter]??0;
   rows[y*(stride+1)+x+1]=(pixels[y*stride+x]!-predictor)&255;
  }
 }
 const header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=channels===4?6:2;
 const chunk=(name:string,data:Buffer)=>{const output=Buffer.alloc(data.length+12);output.writeUInt32BE(data.length);output.write(name,4);data.copy(output,8);return output;};
 const compressed=deflateSync(rows),split=Math.floor(compressed.length/2);
 return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',compressed.subarray(0,split)),chunk('IDAT',compressed.subarray(split)),chunk('IEND',Buffer.alloc(0))]);
}

test('all PNG filters and mixed rows give the same RGB/RGBA target pixels',()=>{
 for(const channels of [3,4] as const){
  const reference=screenshot(channels,[0]);
  for(const filters of [[0],[1],[2],[3],[4],[0,1,2,3,4]]){
   const image=screenshot(channels,filters);
   for(const [x,y] of [[0,0],[.5,.5],[1,1]])assert.equal(sameTargetRegion(reference,image,x!,y!),true,`${channels} channels, filters ${filters}`);
   assert.equal(sameTargetRegion(reference,screenshot(channels,filters,[51,53]),.5,.5),false);
   assert.equal(sameTargetRegion(reference,screenshot(channels,filters,[102,106]),0,0),true);
  }
 }
});

test('invalid or unsupported identical images never bypass the pixel guard',()=>{
 const valid=screenshot(4,[0]),invalid=screenshot(4,[5]),interlaced=Buffer.from(valid),depth=Buffer.from(valid);
 interlaced[28]=1;depth[24]=16;
 for(const image of [Buffer.from('bad'),valid.subarray(0,valid.length-20),invalid,interlaced,depth])assert.equal(sameTargetRegion(image,Buffer.from(image),.5,.5),false);
 for(const value of [NaN,Infinity,-1,1.01])assert.equal(sameTargetRegion(valid,valid,value,.5),false);
});

test('bounded visual search accepts exactly one complete translated patch',()=>{
 const before=patchScreenshot([[100,100]]),moved=patchScreenshot([[132,116]]);
 assert.equal(sameTargetRegion(before,moved,.25,.5),false);
 assert.deepEqual(findTargetRegion(before,moved,.25,.5,32),{x:132/400,y:116/200});
 assert.deepEqual(findTargetRegion(before,before,.25,.5,32),{x:.25,y:.5});
 assert.equal(findTargetRegion(before,moved,.25,.5,31),undefined);
 assert.equal(findTargetRegion(before,patchScreenshot([[132,116]],true),.25,.5,32),undefined);
 assert.equal(findTargetRegion(before,patchScreenshot([[132,116],[280,100]]),.25,.5,256),undefined);
 assert.equal(findTargetRegion(before,before,0,.5,32),undefined);
 for(const radius of [0,-1,257,NaN,Infinity,1.5])assert.equal(findTargetRegion(before,moved,.25,.5,radius),undefined);
 assert.equal(findTargetRegion(Buffer.from('bad'),moved,.25,.5,32),undefined);
});
