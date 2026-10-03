import {z} from 'zod';

const sha=z.string().regex(/^[a-f0-9]{64}$/);
export const AppBuildBindingSchema=z.object({version:z.literal(1),buildId:z.string(),projectId:z.string(),appId:z.string(),platform:z.enum(['android','ios']),artifactSha256:sha,receiptHash:sha,versionCode:z.string().min(1),versionName:z.string(),binary:z.object({kind:z.enum(['apk-sha256','ios-executable-sha256']),sha256:sha}).strict()}).strict();
export type AppBuildBinding=z.infer<typeof AppBuildBindingSchema>;
export interface BuildSelection {buildId?:string;buildBinding?:AppBuildBinding;}
