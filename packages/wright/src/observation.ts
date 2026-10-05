import {bytesHash} from './identity.js';
import type {Element,Observation} from './contracts.js';

export interface ModelObservation {
  id:string;appId:string;width:number;height:number;at:string;
  elements:Element[];treeComplete:boolean;treeError?:string;
  omittedElements:number;truncatedFields:number;
  screenshot?:string;imageHash?:string;screenshotWidth?:number;screenshotHeight?:number;
}

/** One bounded projection for acting and judging. Truncation is evidence loss. */
export function modelObservation(observation:Observation,pixelsAllowed=true):ModelObservation {
  const elements:Element[]=[];let characters=0,truncatedFields=0;
  for(const element of observation.elements.slice(0,1000)){
    const projected={...element};
    for(const key of ['text','description','stateDescription','hint','errorText','paneTitle','placeholder'] as const){
      const value=projected[key];
      if(value&&value.length>2000){projected[key]=value.slice(0,2000);truncatedFields++;}
    }
    const size=JSON.stringify(projected).length;
    if(characters+size>100000)break;
    characters+=size;elements.push(projected);
  }
  const omittedElements=observation.elements.length-elements.length;
  return{id:observation.id,appId:observation.appId,width:observation.width,height:observation.height,at:observation.at,
    elements,treeComplete:observation.treeComplete===true&&!observation.treeError&&!omittedElements&&!truncatedFields,
    treeError:observation.treeError,omittedElements,truncatedFields,
    ...(pixelsAllowed&&observation.screenshot?{screenshot:observation.screenshot,imageHash:bytesHash(Buffer.from(observation.screenshot,'base64')),screenshotWidth:observation.screenshotWidth,screenshotHeight:observation.screenshotHeight}:{}),
  };
}
