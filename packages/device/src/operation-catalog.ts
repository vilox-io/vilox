import {z} from 'zod';
import type {Device} from './contracts.js';
import {ApplicationRequestSchema,type ApplicationRequest} from './applications.js';

/** One registry supplies SDK schemas and the CLI/MCP operation descriptions. */
export const applicationOperations=[
 {operation:'apps.list',cli:'apps',description:'List installed applications',readOnly:true,argument:undefined},
 {operation:'apps.foreground',cli:'foreground',description:'Read the currently foreground native App',readOnly:true,argument:undefined},
 {operation:'apps.info',cli:'info',description:'Read installed application identity',readOnly:true,argument:'appId'},
 {operation:'apps.launch',cli:'open',description:'Launch an application and confirm foreground identity',readOnly:false,argument:'appId'},
 {operation:'apps.terminate',cli:'stop',description:'Terminate an application through its native platform',readOnly:false,argument:'appId'},
 {operation:'apps.install',cli:'install',description:'Install a local APK with optional split APKs, HAP or platform-compatible .app bundle',readOnly:false,argument:'path'},
 {operation:'apps.uninstall',cli:'uninstall',description:'Uninstall an application and verify inventory removal',readOnly:false,argument:'appId'},
] as const;
export function describeApplicationOperations(device:Device){
 return applicationOperations.map(operation=>({...operation,availability:device.status==='offline'||device.status==='unauthorized'?'unavailable':device.status==='driver_unavailable'&&(operation.operation==='apps.foreground'||operation.operation==='apps.launch'||operation.operation==='apps.terminate'&&device.kind==='physical')?'requires_setup':'available',conditions:device.platform==='ios'?['iOS App control requires the configured WDA build','Native installation accepts an extracted .app bundle; simulator/device binaries are distinct',...(operation.operation==='apps.foreground'?['Requires an explicitly prepared control session; standalone reads never start WDA. Use the current debug.attach observation or read inside a prepared test session']:[])]:device.platform==='harmony'?['Use the configured DevEco HDC','Physical installs require valid device signing']:['ADB must authorize this device','Install accepts a base APK and an explicit split APK set'],inputSchema:z.toJSONSchema(ApplicationRequestSchema.options.find(schema=>schema.shape.operation.value===operation.operation)!,{io:'input'})}));
}
export function parseApplicationCommand(command:string,argument:string|undefined,deviceId:string|undefined,restart=false):ApplicationRequest{
 const spec=applicationOperations.find(operation=>operation.cli===command);if(!spec)throw new Error('Unknown device command');
 return ApplicationRequestSchema.parse({operation:spec.operation,deviceId,...(spec.argument?{[spec.argument]:argument}:{}),...(spec.operation==='apps.launch'?{restart}:{})});
}
