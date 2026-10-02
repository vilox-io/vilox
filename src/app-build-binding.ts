import {z} from 'zod';
import {Store,digest} from './store.js';
import {validatedAppBuild} from './app-builds.js';
import type {Project,Device,RunRecord} from './contracts.js';

const sha=z.string().regex(/^[a-f0-9]{64}$/);
export const AppBuildBindingSchema=z.object({version:z.literal(1),buildId:z.string(),projectId:z.string(),appId:z.string(),platform:z.enum(['android','ios']),artifactSha256:sha,receiptHash:sha,versionCode:z.string().min(1),versionName:z.string(),binary:z.object({kind:z.enum(['apk-sha256','ios-executable-sha256']),sha256:sha}).strict()}).strict();
export type AppBuildBinding=z.infer<typeof AppBuildBindingSchema>;
export interface BuildSelection {buildId?:string;buildBinding?:AppBuildBinding;}
const selection=(owner:BuildSelection):BuildSelection=>({...owner.buildId?{buildId:owner.buildId}:{},...owner.buildBinding?{buildBinding:owner.buildBinding}:{}});
export function sameBuildSelection(actual:BuildSelection,expected:BuildSelection){
 if(digest(selection(actual))!==digest(selection(expected)))throw Error('Selected App build binding is missing or changed');
}
/** Only an imported receipt plus validated artifact content can supply expected identity. */
export async function resolveBuildSelection(store:Store,project:Project,buildId?:string,proposed?:AppBuildBinding):Promise<BuildSelection>{
 if(!buildId){if(proposed)throw Error('App build binding requires an imported buildId');return{};}
 const {build,platform,binarySha256,receiptHash}=await validatedAppBuild(store,buildId,project);
 const buildBinding=AppBuildBindingSchema.parse({version:1,buildId,projectId:project.id,appId:project.appId,platform,artifactSha256:build.hash,receiptHash,versionCode:build.versionCode,versionName:build.versionName,binary:{kind:platform==='android'?'apk-sha256':'ios-executable-sha256',sha256:binarySha256}});
 if(proposed)sameBuildSelection({buildId,buildBinding:proposed},{buildId,buildBinding});
 return{buildId,buildBinding};
}
/** Freeze even the unselected state. Mutable orchestration records cannot strip a selection. */
export async function freezeBuildSelection(store:Store,key:string,owner:BuildSelection){
 await store.put('build-selections',key,selection(owner),true);
}
export async function readBuildSelection(store:Store,owner:BuildSelection&{id:string}):Promise<BuildSelection>{
 let frozen:BuildSelection;
 try{frozen=await store.get('build-selections',owner.id);}catch(error:any){
  if(error.code!=='ENOENT')throw error;
  if(owner.buildId||owner.buildBinding)throw Error('Selected App build has no immutable selection record');
  return{}; // Legacy genuinely unselected execution remains supported.
 }
 sameBuildSelection(owner,frozen);
 if(frozen.buildId){const parsed=AppBuildBindingSchema.parse(frozen.buildBinding);if(parsed.buildId!==frozen.buildId)throw Error('Build receipt/binding ID mismatch');}
 else if(frozen.buildBinding)throw Error('Build binding has no selected receipt');
 return frozen;
}
export async function validateOwnerBuild(store:Store,owner:BuildSelection&{id:string;projectId:string}):Promise<BuildSelection>{
 const selected=await readBuildSelection(store,owner);
 return resolveBuildSelection(store,await store.get<Project>('projects',owner.projectId),selected.buildId,selected.buildBinding);
}
export async function taskBuildSelection(store:Store,task:any){
 const selected=await validateOwnerBuild(store,task);
 if(task.missionId){
  const mission=await store.get<any>('missions',task.missionId);
  if(mission.projectId!==task.projectId)throw Error('Task App build mission/project mismatch');
  sameBuildSelection(selected,await readBuildSelection(store,mission));
 }
 return selected;
}
export function assertInstalledBuild(binding:AppBuildBinding,device:Device,actual:Record<string,unknown>|undefined){
 if(device.platform!==binding.platform||binding.platform==='ios'&&device.kind!=='simulator')throw Error('Selected App build device/platform mismatch');
 if(!actual||actual.appId!==binding.appId||String(actual.versionCode??'')!==binding.versionCode||typeof actual.versionName!=='string'||actual.versionName!==binding.versionName||actual.platform!==undefined&&actual.platform!==binding.platform)throw Error('Installed App app/platform/version differs from imported receipt (or proof is missing)');
 if(binding.platform==='android'){
  if(actual.proof!=='installed-apk-sha256'||actual.source!=='android-installed-monolithic-apk'||typeof actual.currentUser!=='string'||!/^(0|[1-9]\d{0,8})$/.test(actual.currentUser)||typeof actual.apkPath!=='string'||!actual.apkPath.startsWith('/')||!actual.apkPath.endsWith('.apk')||actual.apkSha256!==binding.binary.sha256||binding.binary.kind!=='apk-sha256')throw Error('Installed APK SHA256 proof is missing or differs from imported APK');
 }else if(binding.binary.kind!=='ios-executable-sha256'||actual.executableSha256!==binding.binary.sha256||actual.source!=='ios-simctl-installed-bundle')throw Error('Installed iOS executable SHA256 proof is missing or differs from imported executable');
}
export const buildProofScope=(binding:AppBuildBinding)=>binding.platform==='android'?'installed monolithic APK bytes at admission under device lease':'installed iOS executable bytes at admission under device lease; not whole-bundle resource proof';
/** Validate mutable owners against immutable admission evidence, not a self-hashed forged contract. */
export async function assertRunBuild(store:Store,expected:BuildSelection,run:RunRecord,contract:any,allowRejectedSetup=false){
 sameBuildSelection(contract,expected);sameBuildSelection(run as RunRecord&BuildSelection,expected);
 const frozen=await readBuildSelection(store,run as RunRecord&BuildSelection);sameBuildSelection(frozen,expected);
 if(!expected.buildBinding)return;
 const admission=await store.get<any>('build-admissions',run.id);
 sameBuildSelection(admission,expected);
 if(admission.contractHash!==run.contractHash||digest(contract)!==run.contractHash||digest(admission.appIdentity)!==digest(contract.appIdentity))throw Error('Frozen App build admission/contract evidence changed');
 if(allowRejectedSetup&&!admission.accepted&&run.status!=='completed'&&run.verdict!=='passed'&&!run.results.length)return;
 if(admission.accepted!==true||contract.buildAdmission?.accepted!==true)throw Error('Selected App build has no accepted installed-byte admission');
 assertInstalledBuild(expected.buildBinding,run.device,contract.appIdentity);
}
