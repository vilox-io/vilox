import {inflateSync} from 'node:zlib';
function decode(png:Buffer){
 if(png.length<33||png.toString('hex',0,8)!=='89504e470d0a1a0a')throw Error('Invalid PNG');
 const width=png.readUInt32BE(16),height=png.readUInt32BE(20),depth=png[24],color=png[25],channels=color===6?4:color===2?3:0;
 if(!channels||depth!==8||png[28]!==0||width<1||height<1||width*height>16000000)throw Error('Unsupported screenshot encoding');
 const data:Buffer[]=[];for(let offset=8;offset+12<=png.length;){const length=png.readUInt32BE(offset);if(offset+length+12>png.length)throw Error('Truncated PNG');if(png.toString('ascii',offset+4,offset+8)==='IDAT')data.push(png.subarray(offset+8,offset+8+length));offset+=length+12;}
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
