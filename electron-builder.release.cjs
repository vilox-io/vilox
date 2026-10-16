const identity=process.env.VILOX_MAC_SIGN_IDENTITY;
if(!identity?.startsWith('Developer ID Application:'))throw Error('Production requires VILOX_MAC_SIGN_IDENTITY for an installed Developer ID Application certificate');
if(!process.env.APPLE_KEYCHAIN_PROFILE)throw Error('Production requires an existing notarytool APPLE_KEYCHAIN_PROFILE');

module.exports={
  extends:'./electron-builder.yml',
  forceCodeSigning:true,
  mac:{
    identity,
    type:'distribution',
    hardenedRuntime:true,
    entitlements:'assets/entitlements.mac.plist',
    entitlementsInherit:'assets/entitlements.mac.plist',
    binaries:['Contents/Resources/bin/vilox-network'],
    // Preserve the separately built iOS simulator signatures and source inventory.
    signIgnore:['Contents/Resources/native-assets/ios-wda/'],
    notarize:true,
  },
};
