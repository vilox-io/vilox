import {modelObservation,type Observation} from '@vilox/wright';
import type {CallToolResult,ImageContent} from '@modelcontextprotocol/sdk/types.js';

/** MCP carries pixels as images, never as large base64 strings hidden in JSON text. */
export function mcpResult(value:unknown):CallToolResult{
  const images:ImageContent[]=[];
  const visit=(input:unknown):unknown=>{
    if(Array.isArray(input))return input.map(visit);
    if(!input||typeof input!=='object')return input;
    const object=input as Record<string,unknown>;
    if(typeof object.id==='string'&&typeof object.deviceId==='string'&&Array.isArray(object.elements)&&typeof object.appId==='string'){
      const projected=modelObservation(object as unknown as Observation),{screenshot,...observation}=projected;
      const {elements:_,tree:__,screenshot:___,...metadata}=object;
      let imageIndex:number|undefined;
      if(screenshot){imageIndex=images.length;images.push({type:'image',data:screenshot,mimeType:'image/png'});}
      return{...metadata,...observation,...(imageIndex===undefined?{}:{image:{contentIndex:imageIndex+1,mimeType:'image/png'}})};
    }
    if(typeof object.screenshot==='string'&&typeof object.id==='string'&&typeof object.width==='number'&&typeof object.height==='number'){const {screenshot,...rest}=object,mimeType=object.mimeType==='image/jpeg'?'image/jpeg':'image/png';const imageIndex=images.length;images.push({type:'image',data:screenshot,mimeType});return{...visit(rest) as object,image:{contentIndex:imageIndex+1,mimeType}};}
    return Object.fromEntries(Object.entries(object).map(([key,item])=>[key,visit(item)]));
  };
  const projected=visit(value),structured=projected&&typeof projected==='object'&&!Array.isArray(projected)?projected as Record<string,unknown>:{result:projected};
  return{structuredContent:structured,content:[{type:'text',text:JSON.stringify(projected)},...images]};
}
