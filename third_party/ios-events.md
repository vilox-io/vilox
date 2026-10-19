# XCTest event interface source

The small Objective-C interface declarations in `device/ios/Runner/NativeEvents.m` were
checked against Appium WebDriverAgent at commit
`3d6a4e03cdd673e540289c610f7e189f8ffea434`: `PrivateHeaders/XCTest/XCPointerEventPath.h`,
`PrivateHeaders/XCTest/XCSynthesizedEventRecord.h`, and the event-synthesizer completion
call in `WebDriverAgentLib/Utilities/FBXCTestDaemonsProxy.m`.

Upstream: https://github.com/appium/WebDriverAgent/tree/3d6a4e03cdd673e540289c610f7e189f8ffea434

Vilox constructs and journals its own bounded records, validates selectors at runtime,
and consumes the actual daemon completion. It does not embed a WDA server or use a
public synchronous tap as evidence that an event settled. Errors and missing callbacks
remain unresolved. Device/OS qualification is separately required before managed input.
