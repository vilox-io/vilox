import {writeFile} from 'node:fs/promises';
import {z} from 'zod';
import {SuiteReportSchema,TestReportSchema,TestPlanSchema,RuntimeBindingSchema,ExecutionReceiptSchema} from '@vilox/wright';
for(const [name,source] of [['suite-report',SuiteReportSchema],['test-report',TestReportSchema],['test-plan',TestPlanSchema],['runtime-binding',RuntimeBindingSchema],['execution-receipt',ExecutionReceiptSchema]]){
 const schema=z.toJSONSchema(source,{io:'output'});
 await writeFile(new URL(`../packages/wright/schema/${name}.schema.json`,import.meta.url),JSON.stringify({...schema,$id:`https://vilox.invalid/schema/${name}`,title:`Vilox ${name}`},null,2)+'\n');
}
