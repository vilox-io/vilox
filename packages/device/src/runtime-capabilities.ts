import {runtimeProtocolVersion} from './runtime-contract.js';
/** Implementation matrix, not a claim that a particular device has passed a live probe. */
export function runtimeCapabilities(){
  const commands=['snapshot','open_url','tap','long_press','double_tap','fill','tap_point','swipe','back','wait','batch','recover'];
  return{
    protocolVersion:runtimeProtocolVersion,
    hostTransports:['unix-domain-socket'],
    platforms:[
      {platform:'android',kinds:['physical','simulator'],implementation:'implemented',commands,requirements:['ADB connection','unlocked screen','supported tree/input helper'],verifiedHere:'local-contract-tests-only'},
      {platform:'ios',kinds:['physical','simulator'],implementation:'implemented',commands:commands.filter(c=>c!=='back'),requirements:['macOS and Xcode','MTest vendored WDA build','physical: signed runner, trusted developer, USB and iproxy'],verifiedHere:'see per-device acceptance evidence'},
      {platform:'harmony',kinds:['physical','simulator'],implementation:'not_implemented',commands:[],requirements:['HDC','version-matched UiTest service'],reason:'接口预留，尚未接通常驻鸿蒙驱动'},
    ],
    scope:'Device operations and evidence only; no advertising rules, network proxy, model calls or business verdicts.',
  };
}
