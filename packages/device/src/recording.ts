export interface RecordingResult {
 artifacts:string[];
 completeness:'complete'|'partial';
 source:string;
 mode:'native'|'continuous'|'snapshot';
 reason?:string;
 quality?:import('./frames.js').FrameDeliveryQuality;
}
/** Construction has no side effects; ownership is registered before start. */
export interface Recording {
 start():Promise<void>;
 quiesce():void;
 stop():Promise<RecordingResult>;
}
