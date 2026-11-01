import {randomUUID} from "node:crypto";
import {ownOperation,sendOperation,OpError} from "./operation.js";
import {runtime} from "./runtime.js";
import type {AppSDKConnectParams,AppSDKCallParams,AppSDKSession,AppSDKCallResult} from "./generated/protocol.js";

export interface AppSDK {
  connect(request:AppSDKConnectParams):Promise<AppSDKSession>;
  call(request:Omit<AppSDKCallParams,"inputId">):Promise<AppSDKCallResult>;
}
export function createAppSDK():AppSDK {
  return {
    connect:request=>ownOperation(()=>sendOperation<AppSDKSession>("app.sdk.connect",request)),
    call:request=>ownOperation(async()=>{
      const result=await sendOperation<AppSDKCallResult>("app.sdk.call",{...request,inputId:randomUUID()});
      if(result.settlement==="unknown") {
        if(result.effect!=="read")runtime().fenced=true;
        throw new OpError(result.effect==="read"?"APP_SDK_READ_UNCONFIRMED":"APP_SDK_UNCONFIRMED",result);
      }
      if(result.errorCode||result.settlement!=="completed")throw new OpError(result.errorCode??"APP_SDK_NOT_DISPATCHED",result);
      return result;
    }),
  };
}
