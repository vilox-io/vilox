# Device-helper source provenance

The current helper transport and lifecycle are Vela source built directly on
documented Android `AccessibilityService` and `LocalServerSocket` APIs. Collector
revision 27 replaced the earlier newline-framed service with the independently
implemented `DeviceEndpoint`: 32-bit big-endian length framing, fixed client concurrency,
one serialized native-operation executor, peer-UID restriction, bounded payloads
and explicit close/rebind ownership. The host and helper use only this framing;
there is no compatibility path for the former transport.

The only snapshot collector is the pinned Apache-2.0 ARTEMIS adaptation in
`agents/android`. That directory owns window enumeration and semantic tree
capture. Vela owns request identity, snapshot metadata, guarded actions,
password/text normalization, action outcome classification and resource
lifecycle. Android platform APIs and `org.json` are the only runtime
dependencies beyond the retained ARTEMIS source.

Before collector revision 27, private repository history contained a transport
and initial redaction implementation adapted from the company-internal GoblinX
repository. Those files are not the current implementation. A public source
release must be produced from the current reviewed source snapshot rather than
publishing the private Git history that contains the replaced code.

See `agents/android/PROVENANCE.md`, `third_party/source-lock.json` and the pinned
ARTEMIS license for the collector provenance.
