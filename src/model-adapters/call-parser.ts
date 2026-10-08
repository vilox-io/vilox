/** A data parser for the documented GUI model call syntax. It never evaluates
 * model text as JavaScript/Python and accepts exactly one complete call. */
export class PlannerSyntaxError extends Error {
 readonly code='INVALID_MODEL_OUTPUT';
 constructor(){super('Visual planner returned an invalid or unsupported action grammar');}
}
type Value=string|number|boolean|null|Value[];
class Reader {
 private offset=0;
 constructor(private readonly source:string){if(source.length>32768)throw new PlannerSyntaxError();}
 private whitespace(){while(/\s/.test(this.source[this.offset]??'')&&this.offset<this.source.length)this.offset++;}
 private take(value:string){this.whitespace();if(!this.source.startsWith(value,this.offset))throw new PlannerSyntaxError();this.offset+=value.length;}
 private identifier(){this.whitespace();const match=/^[A-Za-z_][A-Za-z0-9_]*/.exec(this.source.slice(this.offset));if(!match||match[0].length>80)throw new PlannerSyntaxError();this.offset+=match[0].length;return match[0];}
 private string(){
  const quote=this.source[this.offset++]!;let result='';
  while(this.offset<this.source.length){
   const char=this.source[this.offset++]!;if(char===quote)return result;
   if(char==='\\'){
    const escaped=this.source[this.offset++]!,escapes:Record<string,string>={n:'\n',r:'\r',t:'\t',b:'\b',f:'\f',"'":"'",'"':'"','\\':'\\','/':'/'};
    if(escaped==='u'){
     const hex=this.source.slice(this.offset,this.offset+4);if(!/^[\da-f]{4}$/i.test(hex))throw new PlannerSyntaxError();result+=String.fromCharCode(parseInt(hex,16));this.offset+=4;
    }else{if(!Object.hasOwn(escapes,escaped))throw new PlannerSyntaxError();result+=escapes[escaped];}
   }else{if(char<' ')throw new PlannerSyntaxError();result+=char;}
  }
  throw new PlannerSyntaxError();
 }
 value(depth=0):Value{
  if(depth>4)throw new PlannerSyntaxError();this.whitespace();const char=this.source[this.offset];
  if(char==='"'||char==="'")return this.string();
  if(char==='['||char==='('){
   const end=char==='['?']':')';this.offset++;const values:Value[]=[];this.whitespace();
   if(this.source[this.offset]===end){this.offset++;return values;}
   for(;;){if(values.length>=16)throw new PlannerSyntaxError();values.push(this.value(depth+1));this.whitespace();if(this.source[this.offset]===end){this.offset++;return values;}this.take(',');}
  }
  const number=/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?/.exec(this.source.slice(this.offset));
  if(number){this.offset+=number[0].length;const value=Number(number[0]);if(!Number.isFinite(value))throw new PlannerSyntaxError();return value;}
  const name=this.identifier();if(name==='True'||name==='true')return true;if(name==='False'||name==='false')return false;if(name==='None'||name==='null')return null;throw new PlannerSyntaxError();
 }
 end(){this.whitespace();if(this.offset!==this.source.length)throw new PlannerSyntaxError();}
 call(){
  const name=this.identifier();this.take('(');const args:Record<string,Value>=Object.create(null);this.whitespace();
  if(this.source[this.offset]!==')')for(;;){
   if(Object.keys(args).length>=12)throw new PlannerSyntaxError();const key=this.identifier();if(Object.hasOwn(args,key))throw new PlannerSyntaxError();this.take('=');args[key]=this.value();this.whitespace();if(this.source[this.offset]===')')break;this.take(',');
  }
  this.take(')');this.end();return{name,args};
 }
}
export const parsePlannerCall=(source:string)=>new Reader(source).call();
export function coordinateList(value:Value|undefined){
 if(typeof value==='string'){const reader=new Reader(value);value=reader.value();reader.end();}
 if(!Array.isArray(value)||(value.length!==2&&value.length!==4)||value.some(part=>typeof part!=='number'||!Number.isFinite(part)))throw new PlannerSyntaxError();
 return value as number[];
}
export function actionKeys(args:Record<string,Value>,required:string[],optional:string[]=[]){
 if(required.some(key=>!Object.hasOwn(args,key))||Object.keys(args).some(key=>![...required,...optional].includes(key)))throw new PlannerSyntaxError();
}
export function actionText(value:Value|undefined,empty=false){if(typeof value!=='string'||value.length>4000||!empty&&!value.trim())throw new PlannerSyntaxError();return value;}
