import {writeFile} from 'node:fs/promises';
import {z} from 'zod';
import {SuiteReportSchema} from '@vela/wright';
const schema=z.toJSONSchema(SuiteReportSchema,{io:'output'});
await writeFile(new URL('../packages/wright/schema/suite-report.schema.json',import.meta.url),JSON.stringify({...schema,$id:'https://vela.invalid/schema/suite-report',title:'Vela suite report'},null,2)+'\n');
