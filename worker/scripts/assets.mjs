import {copyFile,mkdir,rm} from 'node:fs/promises';
await mkdir('dist/generated',{recursive:true});
await copyFile('src/generated/schema.json','dist/generated/schema.json');
await copyFile('../LICENSE','dist/LICENSE');
for(const file of ['runtime.json','runtime-identity.js','runtime-identity.d.ts']) await rm('dist/'+file,{force:true});
