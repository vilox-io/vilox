import {runtimeProtocolVersion} from './runtime-contract.js';
/** Implementation matrix, not a claim that a particular device has passed a live probe. */
export function runtimeCapabilities(){
  const commands=['snapshot','open_url','tap','long_press','double_tap','fill','tap_point','swipe','back','wait','batch','recover','logs'];
  return{
    protocolVersion:runtimeProtocolVersion,
    hostTransports:['unix-domain-socket'],
    platforms:[
      {platform:'android',kinds:['physical','simulator'],implementation:'implemented',commands:[...commands,'webview'],requirements:['ADB connection','unlocked screen','supported tree/input helper','WebView operations require a debuggable App WebView'],verifiedHere:'local-contract-tests-only'},
      {platform:'ios',kinds:['physical','simulator'],implementation:'implemented',commands:commands.filter(c=>c!=='back'),requirements:['macOS and Xcode','MTest vendored WDA build','physical: signed runner, trusted developer, USB and iproxy'],verifiedHere:'see per-device acceptance evidence'},
      {platform:'harmony',kinds:['physical','simulator'],implementation:'implemented',commands,requirements:['HDC and system UiTest'],verifiedHere:'official UiTest was exercised on phone and simulator; video/network not implemented'},
    ],
    appLogs:{modes:['recent','follow'],followDurationMs:[1000,120000],exactCancellation:'logs_cancel',channelScope:'main-process',channelComplete:false,iosKinds:['simulator'],privacySettingsChanged:false},
    appFiles:{operations:['list','read'],platforms:['android','ios','harmony'],androidKinds:['simulator'],iosKinds:['simulator'],harmonyKinds:['simulator'],iosHost:'darwin-arm64',requiresVerifiedNativeAsset:true,atomic:false,
      android:'explicit files_prepare/files_release; run-as current user, admitted code_cache inode and revocable native gate; uncertain preparation retains ownership',harmony:'explicit files_prepare/files_release; official debug sharefs/lower bind/UID/EL2 identity and shell-owned staging gate; uncertain preparation retains ownership',mutations:{operations:['mkdir','remove'],method:'files_mutate',pending:'files_pending',outcome:'files_outcome',ack:'files_ack',kinds:['simulator'],explicitMutationId:true,explicitOptionsAndTimeout:true,unknownReplay:false,retainedUnknownAfterAck:true,nativeResourceRevocationRequired:true,ios:'private durable host gate and tool; no App staging'},completePull:{method:'files_pull',pending:'files_pull_pending',outcome:'files_pull_outcome',ack:'files_pull_ack',chunk:'files_pull_chunk',remove:'files_pull_remove',explicitTransferId:true,explicitTimeoutMs:[100,600000],artifactChunkBytes:65536,fullResultBuffered:false,normalExitAndNativeDrainRequired:true,unknownReplay:false,atomicSnapshot:false},completePush:{method:'files_push',sourceIntake:['files_source_begin','files_source_write','files_source_seal','files_source_status','files_source_remove'],sourceChunkBytes:65536,pending:'files_push_pending',outcome:'files_push_outcome',ack:'files_push_ack',cleanup:'files_push_cleanup',explicitTransferId:true,explicitSourceAndHash:true,explicitModes:['create','replace'],explicitPublication:['atomic','direct'],publicationByPlatform:{android:['atomic','direct'],ios:['atomic','direct'],harmony:['direct']},explicitTimeoutMs:[100,600000],normalIoExitAndNativeDrainRequired:true,publishedBytesVerified:true,unknownReplay:false,namespaceAtomicOnly:true}},
    scope:'Device operations and evidence only; no advertising rules, network proxy, model calls or business verdicts.',
  };
}
