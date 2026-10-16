import {readFile} from 'node:fs/promises';
import path from 'node:path';

const root=path.resolve(new URL('..',import.meta.url).pathname);
const readJson=async file=>JSON.parse(await readFile(path.join(root,file),'utf8'));
const rootManifest=await readJson('package.json');
const version=rootManifest.version;
const packageFiles=['packages/device/package.json','packages/wright/package.json','packages/profile-bilibili/package.json'];
const failures=[];
for(const file of packageFiles){
 const manifest=await readJson(file);
 if(manifest.version!==version)failures.push(`${file}: version ${manifest.version} != root ${version}`);
 for(const section of ['dependencies','devDependencies','optionalDependencies']){
  for(const name of ['@vilox/device','@vilox/wright','@vilox/profile-bilibili']){
   if(manifest[section]?.[name]&&manifest[section][name]!==version)failures.push(`${file}: ${section}.${name} ${manifest[section][name]} != root ${version}`);
  }
 }
}
const plugin=await readJson('.codex-plugin/plugin.json');
if(plugin.version!==version)failures.push(`.codex-plugin/plugin.json: version ${plugin.version} != root ${version}`);
const changelog=await readFile(path.join(root,'CHANGELOG.md'),'utf8');
if(!new RegExp(`^##\\s+${version.replaceAll('.','\\.')}(?:\\s|$)`,'m').test(changelog))failures.push(`CHANGELOG.md: missing ## ${version}`);
if(failures.length){console.error(failures.join('\n'));process.exitCode=1;}else console.log(JSON.stringify({status:'passed',version,packages:packageFiles,plugin:'.codex-plugin/plugin.json',changelog:'CHANGELOG.md'}));
