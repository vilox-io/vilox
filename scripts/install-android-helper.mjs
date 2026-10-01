// Install only an APK whose bytes and authoritative local sources match the manifest.
import {readFile,mkdir,copyFile} from 'node:fs/promises';import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';import path from 'node:path';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const deviceId=process.argv[2];if(!deviceId||deviceId.startsWith('-')||process.argv.length!==3)throw Error('Usage: node scripts/install-android-helper.mjs SERIAL');
const metadata=JSON.parse(await readFile(path.join(root,'bin/mtest-helper.json'),'utf8'));
const hash=async file=>createHash('sha256').update(await readFile(file)).digest('hex');
if(await hash(path.join(root,'bin/mtest-helper.apk'))!==metadata.sha256)throw Error('APK checksum mismatch');
for(const [source,expected] of Object.entries(metadata.sourceFiles))if(await hash(path.join(root,source))!==expected)throw Error('Stale APK; rebuild first: '+source);
const {prepareAndroidDevice}=await import('../packages/device/dist/prepare.js');
const target=path.join(root,'packages/device/assets');await mkdir(target,{recursive:true});for(const name of ['mtest-helper.apk','mtest-helper.json'])await copyFile(path.join(root,'bin',name),path.join(target,name));
process.env.VELA_DEVICE_ASSETS=target;
const result=await prepareAndroidDevice(path.join(root,'outputs/helper-install'),deviceId);console.log(JSON.stringify(result,null,2));
