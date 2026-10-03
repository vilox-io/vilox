import {deflateSync} from 'node:zlib';

/** An exact, distinctive patch with a known translation; no device is involved. */
export function patchScreenshot(positions:Array<[number,number]>,changed=false){
 const width=400,height=200,stride=width*3+1,rows=Buffer.alloc(stride*height);
 for(const [cx,cy] of positions)for(let y=-48;y<=48;y++)for(let x=-48;x<=48;x++)for(let channel=0;channel<3;channel++){
  rows[(cy+y)*stride+1+(cx+x)*3+channel]=((x+48)*17+(y+48)*37+channel*23)%251+1;
 }
 if(changed&&positions.length){const [cx,cy]=positions[0]!;rows[cy*stride+1+cx*3]=0;}
 const header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=2;
 const chunk=(name:string,data:Buffer)=>{const output=Buffer.alloc(data.length+12);output.writeUInt32BE(data.length);output.write(name,4);data.copy(output,8);return output;};
 return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(rows)),chunk('IEND',Buffer.alloc(0))]);
}
