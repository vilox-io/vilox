import {z} from 'zod';

export const NetworkEndpoint=z.string().regex(/^(?:\d{1,3}\.){3}\d{1,3}:[1-9]\d{0,4}$/).refine(value=>value.split(':')[0]!.split('.').every(part=>Number(part)<=255)&&Number(value.split(':')[1])<=65535);
export const DeviceConnectionSchema=z.object({
 version:z.literal(1),deviceId:z.string().min(1).max(256),platform:z.enum(['android','ios','harmony']),
 backend:z.enum(['adb','usbmux','hdc']),transport:z.enum(['usb','network']),target:z.string().min(1).max(256),
 nativeIdentity:z.object({kind:z.enum(['android-serial','apple-udid','harmony-udid']),value:z.string().min(1).max(256)}).strict(),
 aliases:z.array(z.string().min(1).max(256)).max(32),generation:z.string().uuid(),verifiedAt:z.string().datetime(),
}).strict().superRefine((value,context)=>{
 const backend={android:'adb',ios:'usbmux',harmony:'hdc'}[value.platform],kind={android:'android-serial',ios:'apple-udid',harmony:'harmony-udid'}[value.platform];
 if(value.backend!==backend||value.nativeIdentity.kind!==kind)context.addIssue({code:'custom',message:'Connection platform and native identity differ'});
 if(value.platform!=='harmony'&&value.nativeIdentity.value!==value.deviceId||value.platform==='ios'&&value.target!==value.deviceId)context.addIssue({code:'custom',message:'Connection stable device identity differs'});
 if(value.platform==='harmony'&&!/^[A-F0-9]{64}$/.test(value.nativeIdentity.value))context.addIssue({code:'custom',message:'Harmony connection requires its official UDID'});
 if(new Set(value.aliases).size!==value.aliases.length||!value.aliases.includes(value.deviceId))context.addIssue({code:'custom',message:'Connection aliases must include the unique stable device identity'});
 if(value.transport==='network'&&value.platform!=='ios'&&!NetworkEndpoint.safeParse(value.target).success)context.addIssue({code:'custom',message:'Network connection requires an exact IPv4 endpoint'});
});
export type DeviceConnection=z.infer<typeof DeviceConnectionSchema>;
