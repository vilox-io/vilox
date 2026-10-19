#!/usr/bin/env python3
"""Execute the actual Swift checksum implementation against the shared UTF-8 vector."""
from pathlib import Path
import subprocess,tempfile
ROOT=Path(__file__).resolve().parent.parent
with tempfile.TemporaryDirectory(prefix='vilox-journal-swift-') as directory:
 path=Path(directory);main=path/'main.swift'
 main.write_text('''import Foundation
let raw = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
let vector = try JSONSerialization.jsonObject(with: raw) as! [String: Any]
let proof = vector["proof"] as! [String: Any]
guard journalChecksum(proof) == proof["checksum"] as? String else { fatalError("Swift journal checksum differs") }
print("Actual Swift journal digest matches UTF-8 snapshot vector")
''')
 binary=path/'check'
 subprocess.run(['xcrun','swiftc',str(ROOT/'device/ios/Shared/JournalDigest.swift'),str(main),'-o',str(binary)],check=True)
 subprocess.run([str(binary),str(ROOT/'contracts/journal-checksum.json')],check=True)
