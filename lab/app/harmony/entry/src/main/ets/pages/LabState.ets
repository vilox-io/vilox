// Process-wide Lab state shared through AppStorage.
//   labDeepLink      last deep link uri (spec lab-life-deeplink)
//   labDeepLinkSeq   increments on every deep link so the same uri twice still navigates
//   labHybridFrom    "from" query of viloxlab://screen/hybrid?from=...
//   labColdStarts    persisted process start counter (set by EntryAbility)
//   labResumes       returns from background in this process (set by EntryAbility)

export function openDeepLink(uri: string): void {
  AppStorage.setOrCreate<string>('labDeepLink', uri);
  const m = /^viloxlab:\/\/screen\/hybrid\?(?:.*&)?from=([^&]*)/.exec(uri);
  if (m !== null) { AppStorage.setOrCreate<string>('labHybridFrom', decodeURIComponent(m[1])); }
  const seq = AppStorage.get<number>('labDeepLinkSeq') ?? 0;
  AppStorage.setOrCreate<number>('labDeepLinkSeq', seq + 1);
}
