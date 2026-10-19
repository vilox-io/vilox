import {copyFile,mkdir,readFile,writeFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
await mkdir('dist/generated',{recursive:true});await copyFile('src/generated/schema.json','dist/generated/schema.json');
const metadata=JSON.parse(await readFile('package.json','utf8'));
await copyFile('../LICENSE','dist/LICENSE');
const hash=createHash('sha256').update(await readFile('dist/index.js')).digest('hex');
await writeFile('dist/runtime.json',JSON.stringify({version:metadata.version,sdkHash:hash,protocolVersion:'1.0.0'})+'\n');
