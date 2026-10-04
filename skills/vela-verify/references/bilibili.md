# Bilibili profile verification

Load only when the selected Project has `profileId: "bilibili"`.

The Profile owns advertising placements, fixtures, local bapis snapshots,
Bilibili protocol hooks and View/Feed exposure verdicts. Projects without a
profile run directly through Wright Core and must not contain Bilibili profile
checks or custom patch operations.

Preserve descriptor hash, request identity, original-response occupancy guards,
fixture hashes and fixed expected event counts. UI success, fixture construction,
Mock hit and observed wise uploads are separate facts. Relevant TLS failures,
incomplete flow archives, ambiguous identities and unsuccessful business replies
make the result inconclusive or failed; empty capture never proves zero events.

Android can combine UI, Network Mock and exposure evidence. iOS and HarmonyOS
currently retain UI/business-state checks while network-dependent checks remain
unsupported or inconclusive. Use the actual supplied Debug build and record its
platform, device and package identity.
