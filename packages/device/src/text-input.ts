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
