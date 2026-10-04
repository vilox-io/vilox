import type {TestCase} from './contracts.js';

export function coldStartForCase(testCase:Pick<TestCase,'execution'>,options:{requested?:boolean;scoped?:boolean}={}):boolean{
 if(testCase.execution?.launch==='restart'||options.requested===true)return true;
 if(testCase.execution?.launch==='reuse')return false;
 return options.scoped===true;
}
