import deviceInfo from '@ohos.deviceInfo';

// Public API 21 bootCount is maintained by system startup, not by this App.
// The platform reports -1 when unavailable; never turn that into a boot value.
export function runtimeBootIdentity(): string | undefined {
  try {
    if (!(deviceInfo.sdkApiVersion >= 21)) { return undefined; }
    const count = deviceInfo.bootCount;
    if (typeof count !== 'number' || !Number.isSafeInteger(count) || count < 0 || count > 2147483647) {
      return undefined;
    }
    return 'harmony-boot-count:' + count.toString();
  } catch (_) {
    return undefined;
  }
}
