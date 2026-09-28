import {ActionRejectedError} from './errors.js';
export function androidScreenState(policy:string):{locked:boolean}{
 const values=[...policy.matchAll(/^\s*(?:showing|mIsShowing)=(true|false)\s*$/gm)].map(m=>m[1]);
 if(!values.length)throw new ActionRejectedError('无法确认手机解锁状态，请检查设备连接');
 return{locked:values.includes('true')};
}
