import {inflateSync} from 'node:zlib';
function decode(png:Buffer){
 if(png.length<33||png.toString('hex',0,8)!=='89504e470d0a1a0a')throw Error('Invalid PNG');
 const width=png.readUInt32BE(16),height=png.readUInt32BE(20),depth=png[24],color=png[25],channels=color===6?4:color===2?3:0;
 if(!channels||depth!==8||png[28]!==0||width<1||height<1||width*height>16000000)throw Error('Unsupported screenshot encoding');
 const data:Buffer[]=[];for(let offset=8;offset+12<=png.length;){const length=png.readUInt32BE(offset);if(offset+length+12>png.length)throw Error('Truncated PNG');if(png.toString('ascii',offset+4,offset+8)==='IDAT')data.push(png.subarray(offset+8,offset+8+length));offset+=length+12;}
 const stride=width*channels,raw=inflateSync(Buffer.concat(data),{maxOutputLength:(stride+1)*height});if(raw.length!==(stride+1)*height)throw Error('Invalid PNG rows');
 const pixels=Buffer.alloc(stride*height);
 for(let y=0;y<height;y++){const filter=raw[y*(stride+1)]!;if(filter>4)throw Error('Invalid PNG filter');for(let x=0;x<stride;x++){const a=x>=channels?pixels[y*stride+x-channels]!:0,b=y?pixels[(y-1)*stride+x]!:0,c=y&&x>=channels?pixels[(y-1)*stride+x-channels]!:0;const p=a+b-c,pa=Math.abs(p-a),pb=Math.abs(p-b),pc=Math.abs(p-c);const predictor=filter===0?0:filter===1?a:filter===2?b:filter===3?Math.floor((a+b)/2):pa<=pb&&pa<=pc?a:pb<=pc?b:c;pixels[y*stride+x]=(raw[y*(stride+1)+x+1]!+predictor)&255;}}
 return{width,height,channels,pixels};
}
/** Exact local pixels; unsupported encodings reject rather than guess coordinates. */
export function sameTargetRegion(before:Buffer,after:Buffer,x:number,y:number){
 if(before.equals(after))return true;
 try{const a=decode(before),b=decode(after);if(a.width!==b.width||a.height!==b.height||a.channels!==b.channels)return false;const cx=Math.min(a.width-1,Math.floor(x*a.width)),cy=Math.min(a.height-1,Math.floor(y*a.height));const radius=48;
 for(let row=Math.max(0,cy-radius);row<Math.min(a.height,cy+radius+1);row++){const start=(row*a.width+Math.max(0,cx-radius))*a.channels,end=(row*a.width+Math.min(a.width,cx+radius+1))*a.channels;if(!a.pixels.subarray(start,end).equals(b.pixels.subarray(start,end)))return false;}return true;}catch{return false;}
}
