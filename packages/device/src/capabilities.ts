import type {Device} from './contracts.js';
export function deviceCapabilities(device:Device){
 const ready=device.status==='device',android=device.platform==='android';
 const recording={available:ready,format:'video/mp4',audio:false,mode:android?'native':device.platform==='ios'?'continuous':'snapshot',source:android?'android-screenrecord':device.platform==='ios'?'ios-wda-mjpeg':'harmony-uitest-snapshot',conditions:android?['Native recording automatically continues in segments of up to 180 seconds']:['Requires FFmpeg with libx264',...(device.platform==='harmony'?['Snapshot sampling is not high-frame-rate video']:['Requires the authenticated WDA frame stream'])]};
 return{tree:ready,screenshot:ready,actions:ready,recording,webview:android&&ready,systemWindows:android&&ready,reason:ready?'Platform implementation is available; doctor and operation conditions describe native setup':`${device.platform} / ${device.kind} requires native setup`};
}
