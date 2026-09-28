import type {Device} from './contracts.js';
export function deviceCapabilities(device:Device){
 const android=device.platform==='android'&&device.status==='device';
 const ios=device.platform==='ios'&&device.status==='device';
 return{tree:android||ios,screenshot:android||ios,actions:android||ios,recording:android||ios&&device.kind==='simulator',network:android,mock:android,webview:android,systemWindows:android,reason:android?'Android 驱动可用；助手、证书及 WebView 需按设备检查':ios?'iOS WDA UI 驱动可用；网络与 Mock 尚未接通':`${device.platform} / ${device.kind} 未具备可执行驱动`};
}
