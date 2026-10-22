import {copyFile,mkdir,writeFile} from 'node:fs/promises';
import {createRuntimeManifest} from '../dist/runtime-identity.js';
await mkdir('dist/generated',{recursive:true});await copyFile('src/generated/schema.json','dist/generated/schema.json');
await copyFile('../LICENSE','dist/LICENSE');
const manifest=await createRuntimeManifest(process.cwd(),'1.0.0');
await writeFile('dist/runtime.json',JSON.stringify(manifest)+'\n');
