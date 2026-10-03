import {z} from 'zod';

export const ExecutionModeSchema=z.enum(['managed','external']);
export type ExecutionMode=z.infer<typeof ExecutionModeSchema>;
export function executionMode(value:unknown,inherited?:ExecutionMode):ExecutionMode{return ExecutionModeSchema.parse(value??inherited??'managed');}
export function assertExecutionMode(value:unknown,inherited?:ExecutionMode){
  const mode=executionMode(undefined,inherited);
  if(value!==undefined&&executionMode(value)!==mode)throw Error('Execution mode cannot change during continuation; create a new work instead');
  return mode;
}
