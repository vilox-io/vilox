import {readFileSync} from 'node:fs';

export const wrightVersion:string=JSON.parse(readFileSync(new URL('../package.json',import.meta.url),'utf8')).version;
if(!/^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/.test(wrightVersion))throw new Error('Invalid ViloxWright package version');
