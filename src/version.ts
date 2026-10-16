import {readFileSync} from 'node:fs';

/** Product identity comes from the installed manifest, shared by all entry points. */
export const productVersion:string=JSON.parse(readFileSync(new URL('../package.json',import.meta.url),'utf8')).version;
if(!/^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/.test(productVersion))throw new Error('Invalid Vilox package version');
