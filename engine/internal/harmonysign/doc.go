// Package harmonysign obtains HarmonyOS debug signing material from AppGallery
// Connect programmatically, so preparing a device no longer requires the
// operator to click through DevEco Studio. The flow reuses the same endpoints
// DevEco's "automatically generate signature" invokes: one interactive OAuth
// login in the system browser, then team, device, certificate, and profile
// operations over HTTPS. Everything the operator's account already permits is
// performed with the operator's own credentials; nothing here bypasses Huawei
// platform rules.
//
// The produced .p12/.cer/.p7b material lands in the same contract the
// signing engine already consumes: ~/.vilox/device-signing.json. This package
// only obtains and stores material; the providers' signing engine performs
// the actual HAP signing with it.
package harmonysign
