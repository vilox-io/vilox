import Foundation
import CryptoKit

func journalChecksum(_ proof: [String: Any]) -> String {
    var wire = Data()
    func field(_ value: String) { wire.append(Data((String(value.utf8.count) + ":" + value).utf8)) }
    func text(_ object: [String: Any], _ name: String) -> String { object[name] as? String ?? "" }
    func flag(_ object: [String: Any], _ name: String) -> String { object[name] as? Bool == true ? "true" : "false" }
    let entries = (proof["entries"] as? [[String: Any]] ?? []).sorted { text($0, "inputId") < text($1, "inputId") }
    field("vilox-journal-v1")
    for key in ["journalInstanceId", "providerInstance", "fenceEpoch", "fenceSeq"] { field(text(proof, key)) }
    for key in ["complete", "atomicFence", "uniquePath"] { field(flag(proof, key)) }
    field(String(entries.count))
    for entry in entries {
        for key in ["inputId", "payloadHash", "epoch", "providerInstance", "journalInstanceId", "seq", "outcome", "source", "terminalBasis"] { field(text(entry, key)) }
        field(flag(entry, "partial")); field(flag(entry, "activeContact")); field(text(entry, "at"))
    }
    return SHA256.hash(data: wire).map { String(format: "%02x", $0) }.joined()
}
