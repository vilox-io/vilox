import {decodePng,encodePng} from '@vela/device/integration';
import {GroundingDecisionSchema,VisionAdapterSchema,parseExactJSON,type ModelObservation,type VisionAdapter} from '@vela/wright';
import {createHash} from 'node:crypto';
import {z} from 'zod';

export function prepareVisionImage(observation:ModelObservation,raw:VisionAdapter){
 const adapter=VisionAdapterSchema.parse(raw);if(!observation.screenshot)throw new Error('A visual adapter requires screenshot pixels');
 const source=decodePng(Buffer.from(observation.screenshot,'base64')),limit=adapter.image?.maxEdge??Math.max(source.width,source.height),ratio=Math.min(1,limit/Math.max(source.width,source.height));
 const width=Math.max(1,Math.round(source.width*ratio)),height=Math.max(1,Math.round(source.height*ratio)),multiple=adapter.image?.padToMultiple??1,canvasWidth=Math.ceil(width/multiple)*multiple,canvasHeight=Math.ceil(height/multiple)*multiple;
 const pixels=Buffer.alloc(canvasWidth*canvasHeight*source.channels,255);
 for(let y=0;y<height;y++)for(let x=0;x<width;x++){const from=(Math.min(source.height-1,Math.floor(y*source.height/height))*source.width+Math.min(source.width-1,Math.floor(x*source.width/width)))*source.channels,to=(y*canvasWidth+x)*source.channels;source.pixels.copy(pixels,to,from,from+source.channels);}
 const png=encodePng(canvasWidth,canvasHeight,pixels,source.channels as 3|4),sha256=createHash('sha256').update(png).digest('hex');
 // Geometry is supplied beside the pixels. Semantic coordinates are not rescaled or relabelled.
 return{observation:{...observation,screenshot:png.toString('base64'),imageHash:sha256,screenshotWidth:canvasWidth,screenshotHeight:canvasHeight},geometry:{sourceWidth:source.width,sourceHeight:source.height,width,height,canvasWidth,canvasHeight},adapter};
}
const coordinateResult=z.discriminatedUnion('status',[
 z.object({status:z.literal('found'),coordinates:z.union([z.tuple([z.number().finite(),z.number().finite()]),z.tuple([z.number().finite(),z.number().finite(),z.number().finite(),z.number().finite()])]),reason:z.string().min(1).max(2000)}).strict(),
 z.object({status:z.enum(['not_found','ambiguous']),reason:z.string().min(1).max(2000)}).strict(),
]);
export function visionOutputSchema(adapter:VisionAdapter){return adapter.output==='bounds-json'?z.toJSONSchema(GroundingDecisionSchema):z.toJSONSchema(coordinateResult);}

export function decodeVisionTarget(text:string,prepared:ReturnType<typeof prepareVisionImage>){
 const {adapter,geometry:g}=prepared;let status:'found'|'not_found'|'ambiguous',reason:string,coordinates:number[];
 if(adapter.output==='bounds-json'){
  const value=GroundingDecisionSchema.parse(parseExactJSON(text));if(value.status!=='found')return value;
  status='found';reason=value.reason;coordinates=[value.bounds.x,value.bounds.y,value.bounds.x+value.bounds.width,value.bounds.y+value.bounds.height];
 }else if(adapter.output==='coordinates-json'){
  const value=coordinateResult.parse(parseExactJSON(text));if(value.status!=='found')return value;
  status=value.status;reason=value.reason;coordinates=value.coordinates;
 }else{
  // One declared action grammar. Extra actions or prose cannot be accepted as a location.
  const match=/^click\(start_box=['"]\(([-+\d.e]+),\s*([-+\d.e]+)(?:,\s*([-+\d.e]+),\s*([-+\d.e]+))?\)['"]\)$/.exec(text.trim());
  if(!match)throw new Error('UI-TARS grounding must return exactly one click(start_box) location');
  status='found';reason='Declared UI-TARS coordinate location';coordinates=match.slice(1).filter(value=>value!==undefined).map(Number);
 }
 if(adapter.order==='yx'){coordinates=coordinates.length===2?[coordinates[1]!,coordinates[0]!]:[coordinates[1]!,coordinates[0]!,coordinates[3]!,coordinates[2]!];}
 const factor=adapter.coordinates==='normalized-1'?1:adapter.coordinates==='normalized-1000'?1000:undefined;
 const xy=coordinates.map((value,i)=>factor===undefined?value:value/factor*(i%2?g.canvasHeight:g.canvasWidth));
 if(xy.some(value=>!Number.isFinite(value)))throw new Error('Visual coordinates must be finite');
 // A point must cover one native coordinate unit, including high-DPR iOS images.
 let [x,y,right,bottom]=xy;if(xy.length===2){const unitX=g.width/prepared.observation.width,unitY=g.height/prepared.observation.height;x=x!-unitX/2;y=y!-unitY/2;right=x+unitX;bottom=y+unitY;}
 if(x!<0||y!<0||right!>g.width||bottom!>g.height||right!<=x!||bottom!<=y!)throw new Error('Visual output lies outside image content or has inverted bounds');
 return GroundingDecisionSchema.parse({status,reason,bounds:{x:x!/g.width,y:y!/g.height,width:(right!-x!)/g.width,height:(bottom!-y!)/g.height}});
}
