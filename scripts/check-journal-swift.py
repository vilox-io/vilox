#!/usr/bin/env python3
"""Execute Swift journal persistence, checksum and native read wire checks."""
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent.parent
with tempfile.TemporaryDirectory(prefix='vilox-journal-swift-') as directory:
    path = Path(directory)
    main = path / 'main.swift'
    main.write_text('''import Foundation
let raw = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
let vector = try JSONSerialization.jsonObject(with: raw) as! [String: Any]
let proof = vector["proof"] as! [String: Any]
guard journalChecksum(proof) == proof["checksum"] as? String else { fatalError("Swift journal checksum differs") }
let root = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)
let config: [String: Any] = ["controllerBinding": "controller-test", "deviceId": "device-test"]
func command(_ journal: NativeJournal, _ id: String) throws -> [String: Any] {
    return ["inputId": id, "payloadHash": String(repeating: "a", count: 64),
            "controllerBinding": journal.controller, "epoch": try journal.epoch(),
            "providerInstance": journal.providerInstance, "journalInstanceId": journal.journalInstance,
            "operation": "tap", "params": [:]]
}
var old: NativeJournal? = try NativeJournal(config: config, fenceFile: FenceFile(directory: root))
let oldCommand = try command(old!, "old-unknown")
let oldWire = "old-wire"
let (oldReceipt, admitted) = try old!.admit(oldCommand, wire: oldWire)
precondition(admitted)
try old!.progress(oldReceipt, activeContact: true)
let oldProof = try old!.proof()
let oldRow = (oldProof["entries"] as! [[String: Any]])[0]
let oldRowBytes = try jsonBytes(oldRow)
old = nil // The previous producer actually closes its SQLite connection.
let current = try NativeJournal(config: config, fenceFile: FenceFile(directory: root))
precondition(current.providerInstance != oldRow["providerInstance"] as? String)
let first = try command(current, "new-input")
let (receipt, sent) = try current.admit(first, wire: "new-wire")
precondition(sent && receipt["outcome"] as? String == "in_flight")
let second = try command(current, "second-input")
let (blocked, sentAgain) = try current.admit(second, wire: "second-wire")
precondition(!sentAgain && blocked["terminalBasis"] as? String == "native_lane_busy")
_ = try current.fence("2")
let afterFence = try command(current, "after-fence")
let (stillBlocked, afterFenceSent) = try current.admit(afterFence, wire: "after-fence-wire")
precondition(!afterFenceSent && stillBlocked["terminalBasis"] as? String == "native_lane_busy")
let (repeated, replayed) = try current.admit(oldCommand, wire: oldWire)
let repeatedBytes = try jsonBytes(repeated)
precondition(!replayed && repeatedBytes == oldRowBytes)
var conflicted = oldCommand
conflicted["payloadHash"] = String(repeating: "b", count: 64)
var conflictRejected = false
do { _ = try current.admit(conflicted, wire: "different-wire") } catch { conflictRejected = true }
precondition(conflictRejected)
var oldProgressRejected = false
do { try current.progress(oldReceipt, activeContact: false) } catch { oldProgressRejected = true }
precondition(oldProgressRejected)
var oldFinishRejected = false
do { _ = try current.finish(oldReceipt, outcome: "native_settled_ok", basis: "not-real") } catch { oldFinishRejected = true }
precondition(oldFinishRejected)
_ = try current.finish(receipt, outcome: "native_settled_ok", basis: "actual-current-completion")
let final = try current.proof()
let finalOld = (final["entries"] as! [[String: Any]]).first { $0["inputId"] as? String == "old-unknown" }!
let finalOldBytes = try jsonBytes(finalOld)
precondition(finalOldBytes == oldRowBytes)
precondition(final["complete"] as? Bool == true)
print("Actual Swift SQLite journal: current-provider lane, historical unknown preservation, deduplication and checksum passed; no device execution")
''')
    binary = path / 'check'
    sources = ['Shared/JSONValue.swift', 'Shared/FenceFile.swift', 'Shared/Journal.swift', 'Shared/JournalDigest.swift']
    subprocess.run(['xcrun', 'swiftc', *[str(ROOT / 'device/ios' / source) for source in sources], str(main), '-o', str(binary)], check=True)
    subprocess.run([str(binary), str(ROOT / 'contracts/journal-checksum.json'), str(path / 'state')], check=True)
    read_binary = path / 'read-check'
    subprocess.run(['xcrun', 'swiftc',
                    str(ROOT / 'device/ios/Runner/NativeReadError.swift'),
                    str(ROOT / 'device/ios/tests/native-read-error.swift'),
                    '-o', str(read_binary)], check=True)
    subprocess.run([str(read_binary), str(ROOT / 'contracts/schema.json')], check=True)
