import {bytesHash} from './identity.js';
import {projectScreenText,type ScreenTextProjection} from './screen-text.js';
import {assessObservationHealth,type ObservationHealth} from './observation-health.js';
import type {ScreenTextResult} from '@vilox/device/integration';
import {cropPng,hasActionableImage,provesApplicationTree} from '@vilox/device/integration';
import type {Element,ExplorationAction,ExplorationDecision,Observation} from './contracts.js';

export interface ModelObservation {
  id:string;appId:string;width:number;height:number;at:string;
  elements:Element[];treeComplete:boolean;treeError?:string;
  omittedElements:number;truncatedFields:number;
  screenshot?:string;imageHash?:string;screenshotWidth?:number;screenshotHeight?:number;
  screenText?:ScreenTextProjection;
  health?:ObservationHealth;
  visualFrame?:{sourceImageHash:string;rect:{x:number;y:number;width:number;height:number};depth:number};
}

export async function focusedModelObservation(observation:Observation,presented:ModelObservation,decision:Extract<ExplorationDecision,{status:'focus'}>,pixelsAllowed=true):Promise<ModelObservation>{
 if(!pixelsAllowed||!observation.screenshot||!presented.screenshot||!presented.imageHash)throw new Error('Visual focus requires an available screenshot');
 if(decision.observationId!==observation.id||decision.imageHash!==presented.imageHash)throw new Error('Visual focus belongs to a different presented frame');
 const base=presented.visualFrame?.rect??{x:0,y:0,width:1,height:1},depth=(presented.visualFrame?.depth??0)+1;if(depth>2)throw new Error('Visual focus depth exceeds two bounded crops');
 const requested={x:base.x+decision.region.x*base.width,y:base.y+decision.region.y*base.height,width:decision.region.width*base.width,height:decision.region.height*base.height},cropped=cropPng(Buffer.from(observation.screenshot,'base64'),requested),left=cropped.rect.x*observation.width,top=cropped.rect.y*observation.height,logicalWidth=cropped.rect.width*observation.width,logicalHeight=cropped.rect.height*observation.height,right=left+logicalWidth,bottom=top+logicalHeight;
 const selected=observation.elements.filter(element=>element.bounds[2]>left&&element.bounds[0]<right&&element.bounds[3]>top&&element.bounds[1]<bottom),ids=new Set(selected.map(element=>element.id));
 const elements=selected.map(element=>({...element,...(element.parentId&&ids.has(element.parentId)?{}:{parentId:undefined}),bounds:[Math.max(0,element.bounds[0]-left),Math.max(0,element.bounds[1]-top),Math.min(logicalWidth,element.bounds[2]-left),Math.min(logicalHeight,element.bounds[3]-top)] as Element['bounds']}));
 const projection=modelObservation({...observation,width:logicalWidth,height:logicalHeight,elements,treeComplete:false,screenshot:cropped.png.toString('base64'),screenshotWidth:cropped.width,screenshotHeight:cropped.height},pixelsAllowed);
 return{...projection,omittedElements:projection.omittedElements+observation.elements.length-selected.length,visualFrame:{sourceImageHash:bytesHash(Buffer.from(observation.screenshot,'base64')),rect:cropped.rect,depth}};
}

export function resolveFocusedVisualAction(action:ExplorationAction,presented:ModelObservation):ExplorationAction{
 if(action.type!=='tap_visual'||!presented.visualFrame||action.observationId!==presented.id||action.imageHash!==presented.imageHash)return action;
 const {rect,sourceImageHash}=presented.visualFrame;return{...action,imageHash:sourceImageHash,x:rect.x+action.x*rect.width,y:rect.y+action.y*rect.height};
}

/** One bounded projection for acting and judging. Truncation is evidence loss. */
export function modelObservation(observation:Observation,pixelsAllowed=true,screenText?:ScreenTextResult):ModelObservation {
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
  const health=assessObservationHealth({...observation,elements,treeComplete:observation.treeComplete===true&&!omittedElements&&!truncatedFields});
  return{id:observation.id,appId:observation.appId,width:observation.width,height:observation.height,at:observation.at,
    health,
    ...(pixelsAllowed&&hasActionableImage(observation)&&screenText&&screenText.capture.observationId===observation.id&&screenText.capture.deviceId===observation.deviceId&&screenText.capture.appId===observation.appId&&screenText.imageHash===bytesHash(Buffer.from(observation.screenshot,'base64'))?{screenText:projectScreenText(screenText)}:{}),
    elements,treeComplete:provesApplicationTree(observation)&&!observation.treeError&&!omittedElements&&!truncatedFields,
    treeError:observation.treeError,omittedElements,truncatedFields,
    ...(pixelsAllowed&&hasActionableImage(observation)?{screenshot:observation.screenshot,imageHash:bytesHash(Buffer.from(observation.screenshot,'base64')),screenshotWidth:observation.screenshotWidth,screenshotHeight:observation.screenshotHeight}:{}),
  };
}
