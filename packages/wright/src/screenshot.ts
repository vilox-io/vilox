import {z} from 'zod';
import {decodePng,encodePng} from '@vilox/device/integration';

const region=z.object({x:z.number().min(0).max(1),y:z.number().min(0).max(1),width:z.number().positive().max(1),height:z.number().positive().max(1)}).strict().refine(r=>r.x+r.width<=1&&r.y+r.height<=1,'Mask must stay inside the screenshot');
export const ScreenshotOptionsSchema=z.object({
 pixelThreshold:z.number().int().min(0).max(255).default(0),
 maxDiffPixels:z.number().int().min(0).max(16000000).optional(),
 maxDiffRatio:z.number().min(0).max(1).optional(),
 timeoutMs:z.number().int().min(0).max(120000).default(5000),
 masks:z.array(region).max(20).default([]),
}).strict();
export type ScreenshotOptions=z.input<typeof ScreenshotOptionsSchema>;
export const ScreenshotCheckSchema=z.object({reference:z.string().min(1),sha256:z.string().regex(/^[a-f0-9]{64}$/),options:ScreenshotOptionsSchema.prefault({})}).strict();
export const ScreenshotAssertionSchema=z.object({name:z.string().min(1).max(200),baseline:z.string().min(1).max(12*1024*1024),sha256:z.string().regex(/^[a-f0-9]{64}$/),options:ScreenshotOptionsSchema,soft:z.boolean()}).strict();
export type ScreenshotAssertion=z.infer<typeof ScreenshotAssertionSchema>;

/** Compare native pixels, with explicit tolerances and masks. No resizing or baseline update. */
export function compareScreenshots(baseline:Buffer,actual:Buffer,input:ScreenshotOptions={}){
 const options=ScreenshotOptionsSchema.parse(input),expected=decodePng(baseline),observed=decodePng(actual);
 const dimensions={expected:{width:expected.width,height:expected.height},actual:{width:observed.width,height:observed.height}};
 if(expected.width!==observed.width||expected.height!==observed.height)return{passed:false,dimensions,dimensionsMatched:false,comparedPixels:0,changedPixels:0,diffRatio:null};
 const {width,height}=expected,diff=Buffer.alloc(width*height*4),masks=options.masks.map(r=>({left:Math.floor(r.x*width),right:Math.ceil((r.x+r.width)*width),top:Math.floor(r.y*height),bottom:Math.ceil((r.y+r.height)*height)}));
 let comparedPixels=0,changedPixels=0,maskedPixels=0;
 for(let y=0;y<height;y++){
  const rowMasks=masks.filter(mask=>y>=mask.top&&y<mask.bottom);
  for(let x=0;x<width;x++){
   const index=y*width+x,offset=index*4;diff[offset+3]=255;
   if(rowMasks.some(mask=>x>=mask.left&&x<mask.right)){maskedPixels++;diff[offset]=40;diff[offset+1]=80;diff[offset+2]=180;continue;}
   comparedPixels++;let changed=false;
   for(let c=0;c<4;c++){const a=c===3&&expected.channels===3?255:expected.pixels[index*expected.channels+c]!,b=c===3&&observed.channels===3?255:observed.pixels[index*observed.channels+c]!;if(Math.abs(a-b)>options.pixelThreshold)changed=true;}
   if(changed){changedPixels++;diff[offset]=255;}
   else{const gray=Math.round((observed.pixels[index*observed.channels]!+observed.pixels[index*observed.channels+1]!+observed.pixels[index*observed.channels+2]!)/6);diff[offset]=gray;diff[offset+1]=gray;diff[offset+2]=gray;}
  }
 }
 if(!comparedPixels)throw Error('Screenshot masks cover every pixel; no comparison is possible');
 const diffRatio=changedPixels/comparedPixels,maxPixels=options.maxDiffPixels??(options.maxDiffRatio===undefined?0:undefined);
 const passed=(maxPixels===undefined||changedPixels<=maxPixels)&&(options.maxDiffRatio===undefined||diffRatio<=options.maxDiffRatio);
 return{passed,dimensions,dimensionsMatched:true,comparedPixels,changedPixels,maskedPixels,diffRatio,diff:changedPixels?encodePng(width,height,diff):undefined};
}
