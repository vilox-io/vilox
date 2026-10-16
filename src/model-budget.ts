import type {ModelConfig,Project} from '@vilox/wright';

export interface ModelUsage {
 inputTokens?:number;outputTokens?:number;cacheReadTokens?:number;cacheWriteTokens?:number;
 usageStatus:'known'|'estimated'|'unavailable';usageComplete:boolean;
}
export class ModelBudgetError extends Error {
 readonly code='MODEL_BUDGET_EXCEEDED';
 constructor(message:string,readonly diagnostic:{constraint:string;modelDispatched:boolean}){super(message);}
}
type Limits=NonNullable<Project['modelBudget']>;
interface Reservation {input:number;output:number;images:number;cost:number;settled:boolean;inputBounded:boolean;costBounded:boolean;contextWindow?:number;accountedTokens?:number;accountedCost?:number}
const nanoUsd=(value:number,modelDispatched=false)=>{const units=Math.ceil(value*1e9);if(!Number.isSafeInteger(units)||units<0)throw new ModelBudgetError('Model cost cannot be represented safely',{constraint:'pricing',modelDispatched});return units;};

/** Counts the final request, without charging base64 image bytes as text tokens.
 * UTF-8 bytes conservatively reserve text units; they are never reported as
 * measured tokens. Image token/cost ceilings must be explicitly supplied. */
export function requestSize(payload:unknown){
 let images=0;
 const project=(value:unknown):unknown=>{
  if(!value||typeof value!=='object')return value;
  if(Array.isArray(value))return value.map(project);
  const item=value as Record<string,unknown>;
  if(item.type==='input_image'||item.type==='image_url'||item.type==='image'&&item.source||item.inlineData){images++;return{image:'[pixels]',detail:item.detail};}
  return Object.fromEntries(Object.entries(item).map(([key,part])=>[key,project(part)]));
 };
 const bytes=Buffer.byteLength(JSON.stringify(project(payload)),'utf8');
 if(!Number.isSafeInteger(bytes))throw new ModelBudgetError('Model request size is unavailable',{constraint:'input',modelDispatched:false});
 return{textTokenUpperBound:bytes,images};
}

/** One ledger per planning/run operation, shared by all configured roles.
 * Reservation is synchronous, so concurrent requests cannot consume the same
 * remainder. Unknown billing keeps its reservation instead of becoming zero. */
export class ModelBudgetLedger {
 private pendingTokens=0;private settledTokens=0;private pendingCost=0;private settledCost=0;
 private unknownCalls=0;private exhausted=false;
 private tokenCeilingAvailable=true;private costCeilingAvailable=true;
 constructor(private readonly limits:Limits={}){
  if(limits.maxCostUsd!==undefined&&!limits.pricing)throw new ModelBudgetError('A hard model cost allowance requires explicit pricing',{constraint:'pricing',modelDispatched:false});
 }
 reserve(config:ModelConfig,payload:unknown,maxOutputTokens:number){
  const reject=(constraint:string,message:string):never=>{throw new ModelBudgetError(message,{constraint,modelDispatched:false});};
  if(this.exhausted)reject('usage','The provider exceeded its declared request allowance; further model calls are blocked');
  const size=requestSize(payload),tokenLimit=this.limits.maxInputTokens!==undefined||this.limits.maxTotalTokens!==undefined||config.contextWindowTokens!==undefined;
  if(size.images&&tokenLimit&&this.limits.imageTokensUpperBound===undefined)reject('imageTokensUpperBound','Image token ceilings are required for token/context admission');
  const input=size.textTokenUpperBound+size.images*(this.limits.imageTokensUpperBound??0),output=maxOutputTokens;
  if(!Number.isSafeInteger(input+output)||output<1)reject('tokens','Model request token allowance is invalid');
  if(this.limits.maxInputTokens!==undefined&&input>this.limits.maxInputTokens)reject('maxInputTokens','Model input exceeds its explicit allowance');
  if(config.contextWindowTokens!==undefined&&input+output>config.contextWindowTokens)reject('contextWindowTokens','Model request plus reserved output exceeds the declared context window');
  if(this.limits.maxTotalTokens!==undefined&&this.settledTokens+this.pendingTokens+input+output>this.limits.maxTotalTokens)reject('maxTotalTokens','Model operation has no remaining token allowance for this request');
  const pricing=this.limits.pricing;
  if(size.images&&this.limits.maxCostUsd!==undefined&&this.limits.imageTokensUpperBound===undefined&&pricing?.imageUsdUpperBound===undefined)reject('imagePricing','A hard image cost allowance requires an explicit image ceiling');
  const cost=pricing?nanoUsd((input*pricing.inputUsdPerMillion+output*pricing.outputUsdPerMillion)/1e6+(this.limits.imageTokensUpperBound===undefined?size.images*(pricing.imageUsdUpperBound??0):0)):0;
  if(this.limits.maxCostUsd!==undefined&&this.settledCost+this.pendingCost+cost>nanoUsd(this.limits.maxCostUsd))reject('maxCostUsd','Model operation has no remaining cost allowance for this request');
  const reservation:Reservation={input,output,images:size.images,cost,settled:false,inputBounded:!size.images||this.limits.imageTokensUpperBound!==undefined,costBounded:Boolean(pricing)&&(!size.images||this.limits.imageTokensUpperBound!==undefined||pricing?.imageUsdUpperBound!==undefined),contextWindow:config.contextWindowTokens};
  if(size.images&&this.limits.imageTokensUpperBound===undefined)this.tokenCeilingAvailable=false;
  if(size.images&&this.limits.imageTokensUpperBound===undefined&&pricing?.imageUsdUpperBound===undefined)this.costCeilingAvailable=false;
  this.pendingTokens+=input+output;this.pendingCost+=cost;
  return reservation;
 }
 settle(reservation:Reservation,usage?:ModelUsage){
  if(reservation.settled)throw new Error('Model reservation was already settled');
  for(const value of [usage?.inputTokens,usage?.outputTokens])if(value!==undefined&&(!Number.isSafeInteger(value)||value<0))throw new ModelBudgetError('Provider usage is invalid',{constraint:'reportedUsage',modelDispatched:true});
  const known=usage?.usageComplete===true&&usage.inputTokens!==undefined&&usage.outputTokens!==undefined;
  const input=known?usage.inputTokens!:Math.max(usage?.inputTokens??0,reservation.input),output=known?usage.outputTokens!:Math.max(usage?.outputTokens??0,reservation.output),tokens=input+output;
  const cost=this.limits.pricing?nanoUsd((input*this.limits.pricing.inputUsdPerMillion+output*this.limits.pricing.outputUsdPerMillion)/1e6+(this.limits.imageTokensUpperBound===undefined?reservation.images*(this.limits.pricing.imageUsdUpperBound??0):0),true):reservation.cost;
  reservation.settled=true;reservation.accountedTokens=tokens;reservation.accountedCost=cost;this.pendingTokens-=reservation.input+reservation.output;this.pendingCost-=reservation.cost;
  this.settledTokens+=tokens;this.settledCost+=cost;if(!known)this.unknownCalls++;
  // A violated model/provider ceiling cannot authorize dispatch of the answer.
  if(this.limits.maxInputTokens!==undefined&&input>this.limits.maxInputTokens||reservation.contextWindow!==undefined&&tokens>reservation.contextWindow||this.limits.maxTotalTokens!==undefined&&this.settledTokens+this.pendingTokens>this.limits.maxTotalTokens||this.limits.maxCostUsd!==undefined&&this.settledCost+this.pendingCost>nanoUsd(this.limits.maxCostUsd)){
   this.exhausted=true;throw new ModelBudgetError('Provider usage exceeded the model operation allowance',{constraint:'reportedUsage',modelDispatched:true});
  }
  return this.snapshot();
 }
 unsettled(reservation:Reservation,usage?:ModelUsage){
  if(usage?.usageComplete)return undefined;
  return{tokens:reservation.inputBounded?reservation.accountedTokens??reservation.input+reservation.output:undefined,costUpperBoundUsd:reservation.costBounded?(reservation.accountedCost??reservation.cost)/1e9:undefined};
 }
 snapshot(){return{accountedTokens:this.tokenCeilingAvailable?this.settledTokens:undefined,reservedTokens:this.tokenCeilingAvailable?this.pendingTokens:undefined,accountedCostUpperBoundUsd:this.limits.pricing&&this.costCeilingAvailable?this.settledCost/1e9:undefined,reservedCostUpperBoundUsd:this.limits.pricing&&this.costCeilingAvailable?this.pendingCost/1e9:undefined,unmeteredCalls:this.unknownCalls};}
}
