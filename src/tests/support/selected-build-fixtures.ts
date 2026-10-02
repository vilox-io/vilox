import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store} from '../../store.js';
import {ProjectSchema} from '../../contracts.js';
import {importAppBuild} from '../../app-builds.js';
import {resolveBuildSelection,freezeBuildSelection,type BuildSelection} from '../../app-build-binding.js';

export const simulatorManifest={CFBundleIdentifier:'com.bilibili.bilianime',CFBundleVersion:'123',CFBundleShortVersionString:'1.2.3',CFBundleExecutable:'Fixture',CFBundleSupportedPlatforms:['iPhoneSimulator'],DTPlatformName:'iphonesimulator'};
// Same bounded Mach-O fixture as app-builds.test: system lipo/vtool/plutil validate it.
export async function simulatorBundle(root:string,info=simulatorManifest,platform=7,marker=0){
 const app=path.join(root,'Fixture.app');await mkdir(app,{mode:0o755});
 const binary=Buffer.alloc(56);[0xfeedfacf,0x100000c,0,2,1,24,marker,0,0x32,24,platform,0x100000,0x100000,0].forEach((value,index)=>binary.writeUInt32LE(value,index*4));
 await writeFile(path.join(app,'Fixture'),binary,{mode:0o755});await writeFile(path.join(app,'Info.plist'),JSON.stringify(info),{mode:0o644});return app;
}
export async function importedBuildFixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-selected-build-')),store=new Store(path.join(root,'home'));await store.init();
 const sdk=path.join(root,'sdk'),tools=path.join(sdk,'build-tools','99.0.0');await mkdir(tools,{recursive:true});
 await writeFile(path.join(tools,'aapt2'),"#!/bin/sh\nprintf \"package: name='tv.danmaku.bili' versionCode='42' versionName='1.2'\\n\"\n",{mode:0o755});
 const oldHome=process.env.ANDROID_HOME,oldRoot=process.env.ANDROID_SDK_ROOT;process.env.ANDROID_HOME=sdk;process.env.ANDROID_SDK_ROOT=sdk;
 const project=ProjectSchema.parse({id:'p',name:'Synthetic selected-build fixture',appId:'tv.danmaku.bili'});await store.put('projects',project.id,project);
 const apk=path.join(root,'fixture.apk');await writeFile(apk,'synthetic APK A, not a real installable package');const build=await importAppBuild(store,project.id,apk),selected=await resolveBuildSelection(store,project,build.id);
 await writeFile(apk,'synthetic APK B, same manifest version, different bytes');const other=await importAppBuild(store,project.id,apk),candidate=await resolveBuildSelection(store,project,other.id);
 return{root,store,project,build,other,selected,candidate,async close(){if(oldHome===undefined)delete process.env.ANDROID_HOME;else process.env.ANDROID_HOME=oldHome;if(oldRoot===undefined)delete process.env.ANDROID_SDK_ROOT;else process.env.ANDROID_SDK_ROOT=oldRoot;await rm(root,{recursive:true,force:true});}};
}
export function installedAndroid(selected:BuildSelection){return{appId:'tv.danmaku.bili',platform:'android',versionCode:'42',versionName:'1.2',currentUser:'10',apkPath:'/data/app/fixture/base.apk',apkSha256:selected.buildBinding!.binary.sha256,proof:'installed-apk-sha256',source:'android-installed-monolithic-apk'};}
export async function seedVersionWork(store:Store,id:string,projectId:string,reference:BuildSelection={},candidate:BuildSelection={}){
 const now=new Date().toISOString(),work={id,projectId,...reference,candidateBuildId:candidate.buildId,candidateBuildBinding:candidate.buildBinding,title:'Synthetic version owner',kind:'regression',goal:'fixture',executionMode:'external',createdAt:now,updatedAt:now,control:'paused',sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:false,allowAccountActions:false,entries:[],events:[]};
 await freezeBuildSelection(store,id,reference);await freezeBuildSelection(store,id+'_candidate',candidate);await store.put('test-works',id,work);return work;
}
