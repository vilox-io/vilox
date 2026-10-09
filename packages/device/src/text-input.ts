import type {Device} from './contracts.js';

/** XCTest synthesizes keys at this explicitly requested rate. Keep a normal
 * request below seven seconds of typing, with its own transport allowance. */
export const IOS_TEXT_INPUT_FREQUENCY=60;
export function textInputChunkSize(platform:Device['platform']){return platform==='ios'?400:4000;}
export function iosTextInputTimeoutMs(codeUnits:number){
  if(!Number.isSafeInteger(codeUnits)||codeUnits<0||codeUnits>20000)throw new Error('Invalid native input length');
  return Math.max(25000,Math.ceil(codeUnits/IOS_TEXT_INPUT_FREQUENCY*2000)+10000);
}

/** Split without breaking Unicode grapheme clusters. Each piece stays within
 * the native request budget unless one grapheme itself exceeds that budget. */
export function splitTextInput(text:string,maxCodeUnits=4000){
  if(!Number.isInteger(maxCodeUnits)||maxCodeUnits<1)throw new Error('Text input chunk size must be positive');
  const segments=[...new Intl.Segmenter('und',{granularity:'grapheme'}).segment(text)].map(item=>item.segment),pieces:string[]=[];let current='';
  for(const segment of segments){
    if(current&&current.length+segment.length>maxCodeUnits){pieces.push(current);current='';}
    if(!current&&segment.length>maxCodeUnits){pieces.push(segment);continue;}
    current+=segment;
  }
  if(current||!pieces.length)pieces.push(current);
  return pieces;
}
