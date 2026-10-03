import {legacyExactNumberKey} from './legacy-data.js';
/** Internal transport tag. Restored to a JSON number by the network boundary. */
export const exactNumberKey='__vela_exact_json_number__';
const numberToken=/^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;
export function exactNumberLiteral(value:unknown):string|undefined{
 if(!value||typeof value!=='object')return undefined;
 const key=Object.hasOwn(value,exactNumberKey)?exactNumberKey:Object.hasOwn(value,legacyExactNumberKey)?legacyExactNumberKey:undefined;
 if(!key)return undefined;
 const literal=(value as Record<string,unknown>)[key];
 if(Object.keys(value).length!==1||typeof literal!=='string'||literal.length>128||!numberToken.test(literal))throw Error('Invalid exact JSON number marker');
 return literal;
}
export function parseExactJSON(text:string,allowMarkers=true):any{
 return JSON.parse(text,(_key:string,value:unknown,...extra:unknown[])=>{
  if(value&&typeof value==='object'&&(Object.hasOwn(value,exactNumberKey)||Object.hasOwn(value,legacyExactNumberKey))){
   if(!allowMarkers)throw Error('JSON contains a reserved Vela number marker');
   exactNumberLiteral(value);
  }
  if(typeof value==='number'&&(!Number.isFinite(value)||Math.abs(value)>Number.MAX_SAFE_INTEGER)){
   const source=(extra[0] as {source?:string}|undefined)?.source;
   if(!source)throw Error('This runtime cannot preserve JSON numeric precision');
   const marker={[exactNumberKey]:source};exactNumberLiteral(marker);return marker;
  }
  return value;
 });
}
export function stringifyExactJSON(value:unknown,space?:number):string{
 const raw=(JSON as unknown as {rawJSON?:(value:string)=>unknown}).rawJSON;
 return JSON.stringify(value,(_key,value)=>{const literal=exactNumberLiteral(value);if(literal===undefined)return value;if(!raw)throw Error('This runtime cannot render exact JSON numbers');return raw(literal);},space);
}
