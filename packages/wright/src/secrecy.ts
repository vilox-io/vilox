/** Per-attempt secret exposure policy shared by evidence, model input and reports. */
export class SecretLedger {
  private readonly values=new Set<string>();
  private exposed=false;
  get pixelsAllowed(){return !this.exposed;}
  protect(value:string){this.exposed=true;if(value)this.values.add(value);}
  text(input:string){
    let output=input;
    for(const value of [...this.values].sort((a,b)=>b.length-a.length)){
      output=output.replaceAll(JSON.stringify(value).slice(1,-1),'[REDACTED]').replaceAll(value,'[REDACTED]');
    }
    return output;
  }
  redact<T>(input:T):T{
    if(typeof input==='string')return this.text(input) as T;
    if(Array.isArray(input))return input.map(item=>this.redact(item)) as T;
    if(input&&typeof input==='object')return Object.fromEntries(Object.entries(input).map(([key,value])=>[this.text(key),this.redact(value)])) as T;
    return input;
  }
}
