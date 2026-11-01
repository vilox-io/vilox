import {copyFile,mkdir,rm,readdir,access} from 'node:fs/promises';
await mkdir('dist/generated',{recursive:true});
await copyFile('src/generated/schema.json','dist/generated/schema.json');
await copyFile('../LICENSE','dist/LICENSE');
for(const file of ['runtime.json','runtime-identity.js','runtime-identity.d.ts']) await rm('dist/'+file,{force:true});

// tsc retains outputs for deleted modules. Remove only orphaned compiler output
// so a retired author interpreter cannot remain in the shipped runtime.
for (const file of await readdir('dist')) {
  const base=file.endsWith('.d.ts')?file.slice(0,-5):file.endsWith('.js')?file.slice(0,-3):undefined;
  if(!base) continue;
  try { await access('src/'+base+'.ts'); }
  catch(error) { if(error.code!=='ENOENT')throw error; await rm('dist/'+file); }
}
