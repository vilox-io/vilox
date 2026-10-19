# Additional parent counterexample: WDA waits for a native callback on an inspected event path

The statement 'WDA replies only generic OK, therefore it has no useful native completion primitive' is too broad. Parent read the exact source below after discussion02.

- FBXCTestDaemonsProxy.m:106–131 invokes eventSynthesizer synthesizeEvent:completion:, records invokeError, and waits through FBRunLoopSpinner.spinUntilCompletion before returning. This is stronger than a transport-only ACK on this selected path.
- FBRunLoopSpinner.m:25–34 is a class method that loops until its completion block fires; it has no local timeout. Do not confuse it with the instance spinUntilTrue timeout at69–81. A host HTTP timeout can therefore abandon its wait while this native path remains pending.
- This is NOT a durable command journal, exact input-id/epoch receipt, business effect check, whole-WDA proof or proof that killing a runner clears OS/testmanagerd queues. It does establish a candidate completion callback worth reusing/testing in a new narrow provider. A new protocol may reuse independently licensed upstream primitives without any old Vilox compatibility.
- Evidence and source-selection caveats remain: actual OS semantics, errors, lost callbacks and version behavior require the planned controlled spikes/physical checks. No upstream code/devices executed.

Sources (fixed3d6a4e03cdd673e540289c610f7e189f8ffea434):
- https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Utilities/FBXCTestDaemonsProxy.m#L106-L131
  SHA256 b1614812873759bd63f6df6aaecd36d8e556bd7a28890f5680d60b8689ed58f6
- https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Utilities/FBRunLoopSpinner.m#L25-L34
  SHA256 3f7eb640122d1b9ed73c067afcbacead43d7e3bc9eef9838594713e60e023c45
