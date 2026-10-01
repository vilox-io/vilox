import type {Element} from './contracts.js';

// Model-facing MCP results do not need device-only identity and drawing fields.
// The full observation and original tree are still archived by HostSessions.
const elementFields=[
  'id','parentId','windowId','role','className','resourceId','text','textAvailable','description',
  'bounds','clickable','scrollable','editable','enabled','visible','focused',
  'checked','selected','password','placeholder','hint','errorText','paneTitle',
  'heading','stateDescription',
] as const satisfies readonly (keyof Element)[];

function semanticElement(element:Element){
  const result:Record<string,unknown>={};
  for(const field of elementFields){
    const value=element[field];
    if(value!==undefined&&(value!==''||field==='text'&&element.editable===true))result[field]=value;
  }
  return result;
}

function semanticObservation(value:any){
  if(!value||!Array.isArray(value.elements))return value;
  return{...value,view:'semantic',elements:value.elements.map(semanticElement)};
}

/** Only task-scoped MCP output is projected; service/UI contracts stay intact. */
export function modelToolResult(method:string,value:any,detail?:'semantic'|'full'){
  if(detail==='full')return value;
  if(method==='session.observe')return semanticObservation(value);
  if(['session.start','session.case','session.act','session.batch','session.recover'].includes(method)&&value?.observation)
    return{...value,observation:semanticObservation(value.observation)};
  return value;
}
