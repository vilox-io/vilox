import {DiagnosticRequestSchema,diagnosticOperation} from './diagnostics.js';
import type {DeviceOwnership} from './native-process.js';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {z} from 'zod';
import type {Device} from './contracts.js';
import {requireAndroidTransport,type Driver} from './driver.js';
import {ApplicationRequestSchema,resetSelectedAppData,applicationOperation,UnsupportedDeviceOperation} from './applications.js';
import {applicationOperations} from './operation-catalog.js';
import {AppLogRequest,validateAppLogCapture} from './app-logs.js';
import {ActionRejectedError,UnknownActionOutcomeError} from './errors.js';
import {harmonyShell} from './harmony-transport.js';
import {harmonyKeyboardState} from './screen-state.js';
import {EnvironmentTransaction,environmentSupport} from './environment.js';
import {readHarmonyPermission} from './harmony-permissions.js';

const exec=promisify(execFile),deviceId=z.string().min(1),appId=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]*$/);
export const SystemRequestSchema=z.discriminatedUnion('operation',[
 ...DiagnosticRequestSchema.options,
 z.object({operation:z.literal('appData.reset'),deviceId,appId,confirmAppId:appId}).strict(),
 z.object({operation:z.literal('environment.read'),deviceId,setting:z.enum(['appearance','fontScale','animationScale','contentSize'])}).strict(),
 z.object({operation:z.literal('logs.read'),deviceId,appId,options:AppLogRequest}).strict(),
 z.object({operation:z.literal('logs.launch'),deviceId,appId,restartApp:z.literal(true),options:AppLogRequest.refine(value=>value.mode==='follow','Console launch requires follow mode')}).strict(),
 z.object({operation:z.literal('keyboard.read'),deviceId}).strict(),
 z.object({operation:z.literal('audio.probe'),deviceId,source:z.literal('device-output'),durationMs:z.number().int().min(250).max(30000),bucketMs:z.number().int().min(50).max(2000).default(250)}).strict(),
 z.object({operation:z.literal('keyboard.hide'),deviceId,dismissKey:z.string().min(1).max(100).optional()}).strict(),
 z.object({operation:z.literal('clipboard.read'),deviceId,foreground:z.boolean().optional()}).strict(),
 z.object({operation:z.literal('clipboard.write'),deviceId,text:z.string().max(65536),foreground:z.boolean().optional()}).strict(),
 z.object({operation:z.literal('orientation.read'),deviceId}).strict(),
 z.object({operation:z.literal('orientation.set'),deviceId,orientation:z.enum(['portrait','landscape'])}).strict(),
 z.object({operation:z.literal('permissions.set'),deviceId,appId,permission:z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]*$/),state:z.enum(['grant','revoke'])}).strict(),
 z.object({operation:z.literal('permissions.read'),deviceId,appId,permission:z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]*$/)}).strict(),
 z.object({operation:z.literal('buttons.press'),deviceId,button:z.enum(['home','volume_up','volume_down'])}).strict(),
 z.object({operation:z.literal('location.set'),deviceId,latitude:z.number().min(-90).max(90),longitude:z.number().min(-180).max(180)}).strict(),
 z.object({operation:z.literal('location.clear'),deviceId}).strict(),
]);
export type SystemRequest=z.infer<typeof SystemRequestSchema>;
export const DeviceOperationSchema=z.union([ApplicationRequestSchema,SystemRequestSchema]);
type BindDevice<T>=T extends {deviceId:string}?Omit<T,'deviceId'>:never;
export type BoundDeviceOperation=BindDevice<z.input<typeof DeviceOperationSchema>>;
export const systemOperations=[
 {operation:'perf.sample',description:'Capture native App memory or CPU with stable process identity and a bounded window',readOnly:true},
 {operation:'crashes.list',description:'List native retained crashes for one App and explicit time window',readOnly:true},
 {operation:'crashes.detail',description:'Read one immutable crash identity within the selected App and time window',readOnly:true},
 {operation:'appData.reset',description:'Explicitly clear only the selected App data; confirmAppId must match',readOnly:false},
 {operation:'environment.read',description:'Read an exact native environment setting without writing defaults',readOnly:true},
 {operation:'logs.read',description:'Read bounded logs attributed to the current App process',readOnly:true},
 {operation:'logs.launch',description:'Explicitly restart an iOS App and capture bounded stdout; stopping ends that App',readOnly:false},
 {operation:'keyboard.read',description:'Read native keyboard visibility',readOnly:true},
 {operation:'audio.probe',description:'Measure native playback PCM in bounded RMS/peak buckets',readOnly:false},
 {operation:'keyboard.hide',description:'Dismiss a visible keyboard and verify it is hidden',readOnly:false},
 {operation:'clipboard.read',description:'Read native text clipboard; Android requires explicit temporary Helper foreground access',readOnly:true},
 {operation:'clipboard.write',description:'Set native text clipboard and verify exact text',readOnly:false},
 {operation:'orientation.read',description:'Read device rotation policy or iOS interface orientation',readOnly:true},
 {operation:'orientation.set',description:'Set portrait or landscape through the native device control',readOnly:false},
 {operation:'permissions.set',description:'Grant or revoke one explicitly named App permission',readOnly:false},
 {operation:'permissions.read',description:'Read declared App permission state through native PackageManager',readOnly:true},
 {operation:'buttons.press',description:'Press one explicitly selected hardware button',readOnly:false},
 {operation:'location.set',description:'Set simulator GPS coordinates through native simulator control',readOnly:false},
 {operation:'location.clear',description:'Clear an iOS simulator location override',readOnly:false},
] as const;
export function isReadOnlyDeviceOperation(request:{operation:string;foreground?:boolean}){return [...applicationOperations, ...systemOperations].some(operation=>operation.operation===request.operation&&operation.readOnly)&&!(request.operation==='clipboard.read'&&request.foreground===true);}
export function describeSystemOperations(device:Device){return systemOperations.map(operation=>{
 let reason:string|undefined;
 if(operation.operation==='appData.reset'&&(device.platform==='harmony'||device.platform==='ios'&&device.kind==='physical'))reason='This transport has no verified App-data-reset contract';
 if(operation.operation==='environment.read'&&device.platform!=='android'&&!(device.platform==='ios'&&device.kind==='simulator'))reason='Native environment readback requires Android or an iOS simulator';
 if(operation.operation==='logs.launch'&&(device.platform!=='ios'||device.kind!=='physical'))reason='CoreDevice console launch requires a physical iOS device';
 if(operation.operation==='audio.probe'&&device.platform!=='android')reason='This native playback backend currently requires Android 11 or newer; host or microphone audio is not device playback evidence';
 if(device.platform==='harmony'&&!['logs.read','keyboard.read','keyboard.hide','buttons.press','permissions.read','perf.sample','crashes.list','crashes.detail'].includes(operation.operation))reason='The current HDC UiTest transport does not expose a verified native contract for this operation';
 if(operation.operation.startsWith('location.')&&(device.kind!=='simulator'||device.platform==='harmony'))reason='Location overrides require an Android or iOS simulator';
 if(operation.operation==='location.clear'&&device.platform!=='ios')reason='Android emulator console has no location-clear contract; set an explicit replacement location';
 if(operation.operation.startsWith('clipboard.')&&device.platform!=='android'&&device.platform!=='ios')reason='The current Harmony HDC transport has no native clipboard port';
 if(operation.operation==='permissions.read'&&device.platform==='ios')reason='iOS does not expose native App permission readback through this transport';
 if(device.platform==='ios'&&device.kind==='physical'&&(operation.operation==='logs.read'||operation.operation==='permissions.set'))reason='This operation requires an iOS simulator';
 const nativeOnly=device.platform==='ios'&&(operation.operation==='logs.launch'||operation.operation==='perf.sample'||operation.operation.startsWith('crashes.')||device.kind==='simulator'&&(operation.operation.startsWith('clipboard.')||operation.operation==='permissions.set'||operation.operation==='environment.read'||operation.operation==='appData.reset'));
 return{...operation,readOnly:operation.operation==='clipboard.read'&&(device.platform==='android'||device.platform==='ios'&&device.kind==='physical')?false:operation.readOnly,availability:reason?'unsupported':!['device','driver_unavailable'].includes(device.status)?'unavailable':device.status==='driver_unavailable'&&!nativeOnly?'requires_setup':'available',conditions:reason?[reason]:operation.operation.startsWith('crashes.')?['Requires readable native retained crash storage and an explicit App/time window; retained inventory never proves all-history absence']:operation.operation==='perf.sample'?device.platform==='ios'&&device.kind==='physical'?['Requires unlocked, trusted iPhone and xctrace Activity Monitor; memory only']:['Requires stable App PID and complete native memory/CPU clocks']:operation.operation==='environment.read'?['Only native-supported appearance, Android font/animation scale or iOS simulator content size']:operation.operation==='appData.reset'?['Destructive selected-App operation; confirmAppId must exactly match; Android or iOS simulator only']:operation.operation==='logs.launch'?['Requires restartApp:true and follow options; captures stdout and terminates the selected App at the end']:operation.operation.startsWith('clipboard.')&&(device.platform==='android'||device.platform==='ios'&&device.kind==='physical')?['Requires foreground:true; temporarily focuses the owned native helper and restores the original App; counts as a device mutation']:operation.operation==='keyboard.hide'&&device.platform==='ios'?['Requires an explicitly named, uniquely observed dismissKey inside the keyboard; that key may submit the current form']:operation.operation==='permissions.set'?['Explicit App-specific permission change; may terminate the target App']:[],inputSchema:z.toJSONSchema(SystemRequestSchema.options.find(schema=>schema.shape.operation.value===operation.operation)!,{io:'input'})};
});}
async function mutate(work:()=>Promise<unknown>){try{return await work();}catch(error){if(error instanceof ActionRejectedError||error instanceof UnsupportedDeviceOperation)throw error;throw new UnknownActionOutcomeError(error instanceof Error?error.message:String(error),{cause:error});}}
async function keyboard(driver:Driver){const text=(await requireAndroidTransport(driver).shell(['dumpsys','input_method'])).toString(),matches=[...text.matchAll(/\bmInputShown=(true|false)\b/g)];if(matches.length!==1)throw new ActionRejectedError('Native keyboard visibility is unavailable or ambiguous');return matches[0]![1]==='true';}
async function pasteboard(device:Device){return(await exec('xcrun',['simctl','pbpaste',device.id],{timeout:10000,maxBuffer:262144})).stdout;}
export async function deviceOperation(device:Device,driver:Driver,raw:unknown,signal?:AbortSignal,ownership?:DeviceOwnership):Promise<unknown>{
 const request=DeviceOperationSchema.parse(raw);if(request.deviceId!==device.id)throw new ActionRejectedError('Operation device identity differs');signal?.throwIfAborted();
 if(request.operation.startsWith('apps.'))return applicationOperation(device,driver,ApplicationRequestSchema.parse(request));
 const system=SystemRequestSchema.parse(request),capability=describeSystemOperations(device).find(item=>item.operation===system.operation)!;
 if(capability.availability!=='available')throw new UnsupportedDeviceOperation(capability.conditions[0]??'Operation requires native setup');
 if(system.operation==='perf.sample'||system.operation.startsWith('crashes.'))return diagnosticOperation(device,driver,system,signal,ownership);
 if(system.operation==='appData.reset')return resetSelectedAppData(device,driver,system.appId,system.confirmAppId);
 if(system.operation==='environment.read'){if(!environmentSupport(device,system.setting))throw new UnsupportedDeviceOperation('This setting is not readable on this platform');return{deviceId:device.id,setting:system.setting,values:await new EnvironmentTransaction(device,driver).read(system.setting),source:'native-setting-readback'};}
 if(system.operation==='logs.read'){if(!driver.logs)throw new UnsupportedDeviceOperation('App logs are unavailable');return validateAppLogCapture(await driver.logs(system.appId,system.options,signal),system.appId,device.platform,system.options);}
 if(system.operation==='logs.launch'){if(!driver.system)throw new UnsupportedDeviceOperation('CoreDevice console control is unavailable');return mutate(async()=>{const result=await driver.system!(system,signal);try{return validateAppLogCapture(result,system.appId,device.platform,system.options,'launch');}catch(cause){throw new Error('CoreDevice console result failed its App and capture contract',{cause});}});}
 if(system.operation==='audio.probe'){if(!driver.system)throw new UnsupportedDeviceOperation('Native audio probe is unavailable');return mutate(()=>driver.system!(system,signal));}
 if(system.operation==='location.set'||system.operation==='location.clear')return mutate(async()=>{
  if(device.platform==='android'){const response=(await requireAndroidTransport(driver).adb(['emu','geo','fix',String((system as Extract<SystemRequest,{operation:'location.set'}>).longitude),String((system as Extract<SystemRequest,{operation:'location.set'}>).latitude)])).toString();if(!/\bOK\b/.test(response)||/\bKO\b/.test(response))throw new Error('Emulator did not acknowledge location');}
  else await exec('xcrun',['simctl','location',device.id,...(system.operation==='location.clear'?['clear']:['set',`${system.latitude},${system.longitude}`])],{timeout:10000});
  return{receipt:'native-simulator-location-acknowledged',operation:system.operation};
 });
 if(system.operation==='buttons.press'){
  if(device.platform==='ios'){if(device.kind==='simulator'&&system.button!=='home')throw new UnsupportedDeviceOperation('iOS simulator volume buttons are unavailable');if(!driver.system)throw new UnsupportedDeviceOperation('iOS native control is unavailable');return mutate(()=>driver.system!(system));}
  return mutate(async()=>{if(device.platform==='android')await requireAndroidTransport(driver).shell(['input','keyevent',{home:'3',volume_up:'24',volume_down:'25'}[system.button]]);else{const response=await harmonyShell(device.id,['uitest','uiInput','keyEvent',{home:'Home',volume_up:'16',volume_down:'17'}[system.button]],undefined,device.connection);if(/\[Fail\]|Error:|Missing parameter/i.test(response))throw new Error('Harmony button input failed');}return{button:system.button,receipt:'native-input-acknowledged'};});
 }
 if(system.operation.startsWith('clipboard.')&&(device.platform==='android'||device.platform==='ios'&&device.kind==='physical')){if(!('foreground'in system)||system.foreground!==true)throw new ActionRejectedError('Native clipboard access requires explicit foreground:true');if(!driver.system)throw new UnsupportedDeviceOperation('Native clipboard system port is unavailable');return mutate(()=>driver.system!(system));}
 if(system.operation==='clipboard.read')return{text:await pasteboard(device)};
 if(system.operation==='clipboard.write')return mutate(async()=>{await new Promise<void>((resolve,reject)=>{const child=execFile('xcrun',['simctl','pbcopy',device.id],{timeout:10000,maxBuffer:262144},error=>error?reject(error):resolve());child.stdin?.end(system.text);});if(await pasteboard(device)!==system.text)throw Error('Clipboard text readback differs');return{verified:true};});
 if(system.operation==='permissions.read'){if(device.platform==='harmony')return readHarmonyPermission(device.id,system.appId,system.permission,signal);if(!driver.system)throw new UnsupportedDeviceOperation('Native permission state is unavailable');return driver.system(system);}
 if(system.operation==='permissions.set'){
  if(device.platform==='ios'&&!['calendar','contacts-limited','contacts','location','location-always','photos-add','photos','media-library','microphone','motion','reminders','siri'].includes(system.permission))throw new UnsupportedDeviceOperation('Permission is not supported by simctl privacy');
  let user:string|undefined;
  if(device.platform==='android'){
    if(!driver.system)throw new UnsupportedDeviceOperation('Native permission readback requires Vilox Helper');
    user=(await requireAndroidTransport(driver).shell(['am','get-current-user'])).toString().trim();
    const before=await driver.system({operation:'permissions.read',deviceId:device.id,appId:system.appId,permission:system.permission}) as {uid:number;runtime:boolean};
    if(!/^\d+$/.test(user)||Math.floor(before.uid/100000)!==Number(user)||before.runtime!==true)throw new ActionRejectedError('Permission must be a declared runtime permission for the current Android user');
  }
  return mutate(async()=>{if(device.platform==='android'){const native=requireAndroidTransport(driver);await native.shell(['pm',system.state,'--user',user!,system.appId,system.permission]);const after=await driver.system!({operation:'permissions.read',deviceId:device.id,appId:system.appId,permission:system.permission}) as {granted:boolean;uid:number};if(Math.floor(after.uid/100000)!==Number(user)||after.granted!==(system.state==='grant'))throw Error('Permission native readback differs');return{appId:system.appId,permission:system.permission,state:system.state,granted:after.granted,verified:true,receipt:'native-package-manager-readback'};}
   else await exec('xcrun',['simctl','privacy',device.id,system.state,system.permission,system.appId],{timeout:15000});
   return{appId:system.appId,permission:system.permission,state:system.state,receipt:'native-permission-manager-acknowledged'};});
 }
 if(device.platform==='harmony'){
  const state=async()=>harmonyKeyboardState(await harmonyShell(device.id,['hidumper','-s','WindowManagerService','-a','-a'],undefined,device.connection));
  if(system.operation==='keyboard.read')return state();
  if(system.operation==='keyboard.hide'){if(system.dismissKey)throw new UnsupportedDeviceOperation('dismissKey is an iOS option');if(!(await state()).visible)return{visible:false,changed:false};return mutate(async()=>{const response=await harmonyShell(device.id,['uitest','uiInput','keyEvent','Back'],undefined,device.connection);if(/\[Fail\]|Error:/i.test(response))throw new Error('Keyboard dismissal failed');const end=Date.now()+2000;while((await state()).visible){if(Date.now()>=end)throw new Error('Keyboard remained visible');await new Promise(resolve=>setTimeout(resolve,50));}return{visible:false,changed:true};});}
 }
 if(device.platform==='ios'){if(!driver.system)throw new UnsupportedDeviceOperation('Native iOS controls are unavailable');return system.operation.endsWith('.read')?driver.system(system):mutate(()=>driver.system!(system));}
 const native=requireAndroidTransport(driver);
 if(system.operation==='keyboard.read')return{visible:await keyboard(driver)};
 if(system.operation==='keyboard.hide'){
  if(system.dismissKey)throw new UnsupportedDeviceOperation('dismissKey is an iOS keyboard option');
  if(!await keyboard(driver))return{visible:false,changed:false};
  return mutate(async()=>{await native.shell(['input','keyevent','111']);const until=Date.now()+2000;while(await keyboard(driver)){if(Date.now()>=until)throw Error('Keyboard dismissal was not confirmed');await new Promise(resolve=>setTimeout(resolve,50));}return{visible:false,changed:true};});
 }
 const readRotation=async()=>{const policy=(await native.shell(['cmd','window','user-rotation'])).toString().trim();if(!/^(free|lock [0-3])$/.test(policy))throw new ActionRejectedError('Native rotation policy is unavailable');return policy;};
 if(system.operation==='orientation.read')return{policy:await readRotation(),source:'android-window-manager'};
 if(system.operation==='orientation.set')return mutate(async()=>{const rotation=system.orientation==='portrait'?'0':'1';await native.shell(['cmd','window','user-rotation','lock',rotation]);const policy=await readRotation();if(policy!=='lock '+rotation)throw Error('Rotation policy readback differs');return{policy,receipt:'native-rotation-policy-readback',note:'Apps may retain their manifest-constrained orientation'};});
 throw new UnsupportedDeviceOperation('Operation is unavailable');
}
