import { access, copyFile, mkdir, readdir, rm, writeFile } from "node:fs/promises";
import { Ajv2020 } from "ajv/dist/2020.js";
import standaloneCode from "ajv/dist/standalone/index.js";
import schema from "../src/generated/schema.json" with { type: "json" };

await mkdir("dist/generated", { recursive: true });

// Each attempt runs in an isolated process. Compile the contract once here
// instead of loading and compiling its schema in every short-lived Worker.
const ajv = new Ajv2020({ strict: false, validateFormats: false, code: { source: true, lines: true } });
ajv.addSchema(schema);
const validators = {};
for (const name of ["AuthorProject", "AuthorTestOptions", "CheckResult"]) {
  const id = "validate" + name;
  ajv.addSchema({ $ref: schema.$id + "#/$defs/" + name }, id);
  validators[id] = id;
}
await writeFile("dist/validators.cjs", standaloneCode(ajv, validators));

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
