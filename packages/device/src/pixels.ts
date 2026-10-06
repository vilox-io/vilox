import {crc32,deflateSync,inflateSync} from 'node:zlib';
import type {z} from 'zod';
import type {ImageRegionSchema} from './contracts.js';
export function decodePng(png:Buffer){
 if(png.length<33||png.toString('hex',0,8)!=='89504e470d0a1a0a')throw Error('Invalid PNG');
 const width=png.readUInt32BE(16),height=png.readUInt32BE(20),depth=png[24],color=png[25],channels=color===6?4:color===2?3:0;
 if(!channels||depth!==8||png[28]!==0||width<1||height<1||width*height>16000000)throw Error('Unsupported screenshot encoding');
 const data:Buffer[]=[];let ended=false,dataClosed=false,palette=false;
 for(let offset=8;offset+12<=png.length;){
  const length=png.readUInt32BE(offset),end=offset+length+12;if(end>png.length)throw Error('Truncated PNG');const name=png.toString('ascii',offset+4,offset+8);
  if(!/^[A-Za-z]{2}[A-Z][A-Za-z]$/.test(name))throw Error('PNG chunk type is invalid');
  if(png.readUInt32BE(end-4)!==crc32(png.subarray(offset+4,end-4)))throw Error('PNG checksum differs');
  if(offset===8&&(name!=='IHDR'||length!==13)||offset!==8&&name==='IHDR')throw Error('PNG header is invalid');
  if(name==='tRNS'||name[0]===name[0]!.toUpperCase()&&!['IHDR','IDAT','IEND','PLTE'].includes(name))throw Error('Unsupported PNG chunk');
  if(name==='IDAT'){if(dataClosed)throw Error('PNG image chunks are out of order');data.push(png.subarray(offset+8,end-4));}
  else if(data.length)dataClosed=true;
  if(name==='PLTE'){if(palette||data.length||!length||length%3||length>768)throw Error('PNG palette is invalid');palette=true;}
  if(name==='IEND'){if(length||end!==png.length)throw Error('PNG ending is invalid');ended=true;break;}offset=end;
 }
 if(!ended||!data.length||png[26]!==0||png[27]!==0)throw Error('Incomplete PNG');
 const stride=width*channels,raw=inflateSync(Buffer.concat(data),{maxOutputLength:(stride+1)*height});if(raw.length!==(stride+1)*height)throw Error('Invalid PNG rows');
 const pixels=Buffer.alloc(stride*height);
 // PNG chooses one predictor per row. Do not compute Paeth for simpler rows.
 for(let y=0;y<height;y++){
  const source=y*(stride+1)+1,row=y*stride,previous=row-stride,filter=raw[source-1]!;
  if(filter>4)throw Error('Invalid PNG filter');
  if(filter===0||filter===2&&y===0){raw.copy(pixels,row,source,source+stride);continue;}
  if(filter===1){for(let x=0;x<stride;x++)pixels[row+x]=(raw[source+x]!+(x>=channels?pixels[row+x-channels]!:0))&255;}
  else if(filter===2){for(let x=0;x<stride;x++)pixels[row+x]=(raw[source+x]!+pixels[previous+x]!)&255;}
  else if(filter===3){for(let x=0;x<stride;x++){const a=x>=channels?pixels[row+x-channels]!:0,b=y?pixels[previous+x]!:0;pixels[row+x]=(raw[source+x]!+Math.floor((a+b)/2))&255;}}
  else{for(let x=0;x<stride;x++){const a=x>=channels?pixels[row+x-channels]!:0,b=y?pixels[previous+x]!:0,c=y&&x>=channels?pixels[previous+x-channels]!:0;const p=a+b-c,pa=Math.abs(p-a),pb=Math.abs(p-b),pc=Math.abs(p-c);pixels[row+x]=(raw[source+x]!+(pa<=pb&&pa<=pc?a:pb<=pc?b:c))&255;}}
 }
 return{width,height,channels,pixels};
}
const decode=decodePng;

function chunk(name:string,data:Buffer){const result=Buffer.alloc(data.length+12);result.writeUInt32BE(data.length);result.write(name,4);data.copy(result,8);result.writeUInt32BE(crc32(result.subarray(4,8+data.length)),8+data.length);return result;}

export function encodePng(width:number,height:number,pixels:Buffer,channels:3|4=4){
 if(![3,4].includes(channels)||!Number.isSafeInteger(width)||!Number.isSafeInteger(height)||width<=0||height<=0||width*height>16000000||pixels.length!==width*height*channels)throw Error('Invalid PNG geometry');
 const stride=width*channels,raw=Buffer.alloc((stride+1)*height);
 for(let row=0;row<height;row++)pixels.copy(raw,row*(stride+1)+1,row*stride,(row+1)*stride);
 const header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=channels===4?6:2;
 return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(raw)),chunk('IEND',Buffer.alloc(0))]);
}

/** Crop a normalized screenshot region while preserving lossless RGB/RGBA pixels. */
export function cropPng(input:Buffer,rect:{x:number;y:number;width:number;height:number}){
 const source=decode(input),values=[rect.x,rect.y,rect.width,rect.height];if(values.some(value=>!Number.isFinite(value))||rect.x<0||rect.y<0||rect.width<=0||rect.height<=0||rect.x+rect.width>1||rect.y+rect.height>1)throw Error('Invalid normalized crop region');
 const left=Math.floor(rect.x*source.width),top=Math.floor(rect.y*source.height),right=Math.min(source.width,Math.max(left+1,Math.ceil((rect.x+rect.width)*source.width))),bottom=Math.min(source.height,Math.max(top+1,Math.ceil((rect.y+rect.height)*source.height))),width=right-left,height=bottom-top,stride=width*source.channels,raw=Buffer.alloc((stride+1)*height),sourceStride=source.width*source.channels;
 for(let row=0;row<height;row++){raw[row*(stride+1)]=0;source.pixels.copy(raw,row*(stride+1)+1,(top+row)*sourceStride+left*source.channels,(top+row)*sourceStride+right*source.channels);}
 const header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=source.channels===4?6:2;
 return{png:Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(raw)),chunk('IEND',Buffer.alloc(0))]),width,height,rect:{x:left/source.width,y:top/source.height,width:width/source.width,height:height/source.height}};
}
/** Grounded targets validate the whole selected region, not only the center patch. */
export function sameImageRegion(before:Buffer,after:Buffer,region:z.infer<typeof ImageRegionSchema>){
 try{
  const a=decodePng(before),b=decodePng(after);
  if(a.width!==b.width||a.height!==b.height||![region.x,region.y,region.width,region.height].every(Number.isFinite)||region.x<0||region.y<0||region.width<=0||region.height<=0||region.x+region.width>1||region.y+region.height>1)return false;
  const left=Math.floor(region.x*a.width),right=Math.ceil((region.x+region.width)*a.width),top=Math.floor(region.y*a.height),bottom=Math.ceil((region.y+region.height)*a.height);
  for(let y=top;y<bottom;y++)for(let x=left;x<right;x++)for(let c=0;c<4;c++){const index=y*a.width+x,av=c===3&&a.channels===3?255:a.pixels[index*a.channels+c],bv=c===3&&b.channels===3?255:b.pixels[index*b.channels+c];if(av!==bv)return false;}
  return true;
 }catch{return false;}
}
/** Exact local pixels; unsupported encodings reject rather than guess coordinates. */
export function sameTargetRegion(before:Buffer,after:Buffer,x:number,y:number){
 if(!Number.isFinite(x)||!Number.isFinite(y)||x<0||x>1||y<0||y>1)return false;
 try{const a=decode(before);if(before.equals(after))return true;const b=decode(after);if(a.width!==b.width||a.height!==b.height||a.channels!==b.channels)return false;const cx=Math.min(a.width-1,Math.floor(x*a.width)),cy=Math.min(a.height-1,Math.floor(y*a.height));const radius=48;
 let pixels=0,changed=0,totalDifference=0;
 for(let row=Math.max(0,cy-radius);row<Math.min(a.height,cy+radius+1);row++)for(let column=Math.max(0,cx-radius);column<Math.min(a.width,cx+radius+1);column++){
  const offset=(row*a.width+column)*a.channels;let pixelChanged=false;
  for(let channel=0;channel<a.channels;channel++){const difference=Math.abs(a.pixels[offset+channel]!-b.pixels[offset+channel]!);totalDifference+=difference;if(difference>8)pixelChanged=true;}
  pixels++;if(pixelChanged)changed++;
 }
 // Permit only sparse transient overlays such as Android's touch crosshair or
 // a caret. A changed icon/block exceeds either the 1% pixels or mean delta.
 return changed<=Math.max(1,Math.floor(pixels*.01))&&totalDifference/(pixels*a.channels)<=2;
 }catch{return false;}
}

/** Locate exactly one translated 97px target patch inside an explicit pixel budget. */
export function findTargetRegion(before:Buffer,after:Buffer,x:number,y:number,searchRadiusPx:number){
 if(!Number.isFinite(x)||!Number.isFinite(y)||x<0||x>1||y<0||y>1||!Number.isInteger(searchRadiusPx)||searchRadiusPx<1||searchRadiusPx>256)return;
 try{
  const a=decode(before),b=decode(after),radius=48,size=radius*2+1;
  if(a.width!==b.width||a.height!==b.height||a.channels!==b.channels)return;
  const cx=Math.min(a.width-1,Math.floor(x*a.width)),cy=Math.min(a.height-1,Math.floor(y*a.height)),left=cx-radius,top=cy-radius;
  // Edge-clipped references cannot acquire previously unseen target pixels.
  if(left<0||top<0||left+size>a.width||top+size>a.height)return;
  const stride=a.width*a.channels,patchBytes=size*a.channels;
  let needleRow=0,mostChanges=-1;
  for(let dy=0;dy<size;dy++){
   const start=(top+dy)*stride+left*a.channels;let changes=0;
   for(let offset=a.channels;offset<patchBytes;offset++)if(a.pixels[start+offset]!==a.pixels[start+offset-a.channels])changes++;
   if(changes>mostChanges){needleRow=dy;mostChanges=changes;}
  }
  const needleStart=(top+needleRow)*stride+left*a.channels,needle=a.pixels.subarray(needleStart,needleStart+patchBytes);
  const minLeft=Math.max(0,left-searchRadiusPx),maxLeft=Math.min(a.width-size,left+searchRadiusPx);
  const minTop=Math.max(0,top-searchRadiusPx),maxTop=Math.min(a.height-size,top+searchRadiusPx);
  let found:{x:number;y:number}|undefined;
  for(let row=minTop;row<=maxTop;row++){
   const line=b.pixels.subarray((row+needleRow)*stride+minLeft*a.channels,(row+needleRow)*stride+maxLeft*a.channels+patchBytes);
   for(let offset=line.indexOf(needle);offset>=0;offset=line.indexOf(needle,offset+1)){
    if(offset%a.channels!==0)continue;
    const column=minLeft+offset/a.channels;
    let matches=true;
    for(let dy=0;dy<size;dy++){
     if(dy===needleRow)continue;
     const reference=(top+dy)*stride+left*a.channels,current=(row+dy)*stride+column*a.channels;
     if(!a.pixels.subarray(reference,reference+patchBytes).equals(b.pixels.subarray(current,current+patchBytes))){matches=false;break;}
    }
    if(matches){
     if(found)return; // No best-match guess when repeated targets are present.
     found={x:column===left?x:(column+radius)/a.width,y:row===top?y:(row+radius)/a.height};
    }
   }
  }
  return found;
 }catch{return;}
}
