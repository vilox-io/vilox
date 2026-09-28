import type {TestCase} from './contracts.js';

/** Missing policy in old scoped plans keeps their previous isolated launch behavior. */
export function coldStartForCase(testCase:Pick<TestCase,'execution'>,options:{requested?:boolean;scoped?:boolean;legacyColdStart?:boolean}={}):boolean{
 if(testCase.execution?.launch==='restart'||options.requested===true)return true;
 if(testCase.execution?.launch==='reuse')return false;
 return options.legacyColdStart??(options.scoped===true);
}
