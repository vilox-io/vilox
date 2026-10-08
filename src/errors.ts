import {ZodError} from 'zod';
export interface OperationError {code:string;message:string;retryable:false;details?:unknown}
const codes=new Set(['ACTION_REJECTED','TARGET_CHANGED','TARGET_NOT_READY','OBSERVATION_UNAVAILABLE','ACTION_OUTCOME_UNKNOWN','DEVICE_BUSY','RECOVERY_REQUIRED','TEST_INPUT_CHANGED','TEST_MODULE_UNDECLARED','UNSUPPORTED_CAPABILITY','TIMEOUT','CLEANUP_TIMEOUT','INVALID_INPUT','RUNTIME_CHANGED','CODE_EXECUTION_FAILED','MODEL_TRANSPORT_FAILED','MODEL_BUDGET_EXCEEDED','INVALID_MODEL_OUTPUT']);
/** Codes describe evidence; they never grant permission to replay a mutation. */
export function operationError(error:unknown):OperationError{
  if(error instanceof ZodError)return{code:'INVALID_INPUT',message:'Operation input failed validation',retryable:false,details:error.issues};
  const value=error as {code?:unknown;message?:unknown;diagnostic?:unknown};
  return{code:typeof value?.code==='string'&&codes.has(value.code)?value.code:'INTERNAL_ERROR',message:error instanceof Error?error.message:String(error),retryable:false,...(value?.diagnostic?{details:value.diagnostic}:{})};
}
