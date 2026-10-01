import type {Device} from './contracts.js';
export function deviceCapabilities(device:Device){
 const android=device.platform==='android'&&device.status==='device';
 const ios=device.platform==='ios'&&device.status==='device';
 const harmony=device.platform==='harmony'&&device.status==='device';
 return{tree:android||ios||harmony,screenshot:android||ios||harmony,actions:android||ios||harmony,recording:android||ios&&device.kind==='simulator',network:android,mock:android,webview:android,systemWindows:android,reason:android?'Android 驱动可用；助手、证书及 WebView 需按设备检查':ios?'iOS WDA UI 驱动可用；网络与 Mock 尚未接通':harmony?'鸿蒙使用 HDC／官方 UiTest，无需 HAP；录像与网络尚未支持':`${device.platform} / ${device.kind} 未具备可执行驱动`};
}
