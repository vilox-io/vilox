import type {Device} from './contracts.js';
import {harmonyScreenConfigured} from './harmony-screen.js';
export function deviceCapabilities(device:Device){
 const ready=device.status==='device',android=device.platform==='android';
 const signed=harmonyScreenConfigured(),harmonySource=signed?'harmony-testkit-screen':'harmony-uitest-snapshot',harmonyMode=signed?'continuous':'snapshot';
 const conditions=android?['Requires the bundled scrcpy 3.3.3 server, local TCP ADB and FFmpeg H.264/MJPEG support; no input or settings channel']:device.platform==='ios'?['Requires the authenticated WDA frame stream']:signed?['Requires the explicitly selected, signed and installed Vela TestKit runner; no fallback on startup failure','Read-only native PNG capture; device-dependent cadence, no guaranteed frame rate']:['Bounded official UiTest screenshot sampling; no native stream is configured'];
 const recording={available:ready,format:'video/mp4',audio:false,mode:android?'native':device.platform==='ios'?'continuous':harmonyMode,source:android?'android-screenrecord':device.platform==='ios'?'ios-wda-mjpeg':harmonySource,conditions:android?['Native recording automatically continues in segments of up to 180 seconds']:['Requires FFmpeg with libx264',...conditions]};
 const frames={available:ready,mode:device.platform==='harmony'?harmonyMode:'continuous',source:android?'android-scrcpy-h264':device.platform==='ios'?'ios-wda-mjpeg':harmonySource,conditions};
 const webviewConditions=android?['The selected App must expose a debuggable WebView']:device.platform==='ios'?['The selected App must expose an inspectable WKWebView; WebKit targets are bound to its native installed App PID']:['ArkWeb API 20+ explicit TCP debugging; VELA_HARMONY_WEBVIEW_PORT must match the App-owned listening socket; native process identity and TCP socket UID/inode must be readable'];
 return{tree:ready,screenshot:ready,actions:ready,recording,frames,webview:ready,webviewConditions,systemWindows:android&&ready,reason:ready?'Platform implementation is available; doctor and operation conditions describe native setup':`${device.platform} / ${device.kind} requires native setup`};
}
