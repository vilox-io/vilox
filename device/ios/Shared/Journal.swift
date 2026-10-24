import Foundation
import SQLite3
import CryptoKit

final class NativeJournal {
    private var db: OpaquePointer?
    let fenceFile: FenceFile
    let providerInstance = UUID().uuidString
    private(set) var journalInstance = ""
    let controller: String
    let deviceId: String
    private let lock = NSLock()
    private var broken = false

    convenience init(config: [String: Any], group: String?) throws {
        try self.init(config: config, fenceFile: FenceFile(group: group))
    }
    init(config: [String: Any], fenceFile: FenceFile) throws {
        controller = try required(config, "controllerBinding")
        deviceId = try required(config, "deviceId")
        self.fenceFile = fenceFile
        guard sqlite3_open(fenceFile.directory.appendingPathComponent("journal.sqlite").path, &db) == SQLITE_OK else {
            throw ViloxError.invalid("journal open")
        }
        try execute("PRAGMA journal_mode=WAL")
        try execute("PRAGMA synchronous=FULL")
        try execute("CREATE TABLE IF NOT EXISTS meta(name TEXT PRIMARY KEY,value TEXT NOT NULL)")
        try execute("CREATE TABLE IF NOT EXISTS inputs(id TEXT PRIMARY KEY,hash TEXT NOT NULL,wire TEXT NOT NULL,body TEXT NOT NULL)")
        try execute("CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT,body TEXT)")
        try execute("INSERT OR IGNORE INTO meta VALUES('instance',?)", [UUID().uuidString])
        journalInstance = try scalar("SELECT value FROM meta WHERE name='instance'")
    }
    deinit { sqlite3_close(db) }

    private func statement(_ sql: String, _ values: [String]) throws -> OpaquePointer {
        var stmt: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &stmt, nil) == SQLITE_OK, let stmt = stmt else {
            throw ViloxError.invalid("journal statement")
        }
        for (index, value) in values.enumerated() {
            let result = value.withCString { sqlite3_bind_text(stmt, Int32(index + 1), $0, -1, unsafeBitCast(-1, to: sqlite3_destructor_type.self)) }
            if result != SQLITE_OK { sqlite3_finalize(stmt); throw ViloxError.invalid("journal binding") }
        }
        return stmt
    }
    private func execute(_ sql: String, _ values: [String] = []) throws {
        let stmt = try statement(sql, values)
        defer { sqlite3_finalize(stmt) }
        var result = sqlite3_step(stmt)
        while result == SQLITE_ROW { result = sqlite3_step(stmt) }
        guard result == SQLITE_DONE else { throw ViloxError.invalid("journal write") }
    }
    private func scalar(_ sql: String, _ values: [String] = []) throws -> String {
        let stmt = try statement(sql, values)
        defer { sqlite3_finalize(stmt) }
        guard sqlite3_step(stmt) == SQLITE_ROW, let text = sqlite3_column_text(stmt, 0) else { throw ViloxError.invalid("journal scalar") }
        return String(cString: text)
    }
    private func transaction<T>(_ body: () throws -> T) throws -> T {
        guard !broken else { throw ViloxError.invalid("journal writes disabled") }
        do {
            try execute("BEGIN IMMEDIATE")
            let result = try body()
            try execute("COMMIT")
            return result
        } catch {
            try? execute("ROLLBACK")
            broken = true
            throw error
        }
    }
    private func event(_ kind: String, _ body: [String: Any]) throws -> String {
        try execute("INSERT INTO events(kind,body) VALUES(?,?)", [kind, String(decoding: try jsonBytes(body), as: UTF8.self)])
        return String(sqlite3_last_insert_rowid(db))
    }
    private func update(_ original: [String: Any], kind: String, changes: [String: Any]) throws -> [String: Any] {
        let id = try required(original, "inputId")
        var row = try jsonObject(Data(scalar("SELECT body FROM inputs WHERE id=?", [id]).utf8))
        guard row["payloadHash"] as? String == original["payloadHash"] as? String,
              row["providerInstance"] as? String == providerInstance,
              row["providerInstance"] as? String == original["providerInstance"] as? String,
              row["journalInstanceId"] as? String == journalInstance,
              row["journalInstanceId"] as? String == original["journalInstanceId"] as? String,
              row["epoch"] as? String == original["epoch"] as? String,
              row["outcome"] as? String == "in_flight" else { throw ViloxError.invalid("input transition conflict") }
        for (key, value) in changes { row[key] = value }
        row["at"] = ISO8601DateFormatter().string(from: Date())
        return try transaction {
            row["seq"] = try event(kind, row)
            try execute("UPDATE inputs SET body=? WHERE id=?", [String(decoding: try jsonBytes(row), as: UTF8.self), id])
            return row
        }
    }
    func epoch() throws -> String { try fenceFile.locked { String(try fenceFile.epochUnlocked()) } }

    func admit(_ command: [String: Any], wire: String) throws -> ([String: Any], Bool) {
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked {
            guard !broken, try scalar("PRAGMA integrity_check") == "ok" else { throw ViloxError.invalid("journal integrity") }
            let id = try required(command, "inputId"), hash = try required(command, "payloadHash")
            let stmt = try statement("SELECT hash,wire,body FROM inputs WHERE id=?", [id])
            defer { sqlite3_finalize(stmt) }
            let result = sqlite3_step(stmt)
            if result == SQLITE_ROW {
                guard String(cString: sqlite3_column_text(stmt, 0)) == hash,
                      String(cString: sqlite3_column_text(stmt, 1)) == wire else { throw ViloxError.invalid("INPUT_ID_CONFLICT") }
                return (try jsonObject(Data(String(cString: sqlite3_column_text(stmt, 2)).utf8)), false)
            }
            guard result == SQLITE_DONE else { throw ViloxError.invalid("journal read incomplete") }
            var receipt: [String: Any] = ["inputId": id, "payloadHash": hash, "epoch": try required(command, "epoch"),
                "providerInstance": providerInstance, "journalInstanceId": journalInstance,
                "outcome": "in_flight", "source": "device_journal", "activeContact": false,
                "at": ISO8601DateFormatter().string(from: Date())]
            func rejected(_ reason: String) -> ([String: Any], Bool) {
                receipt["outcome"] = "rejected_before_effect"; receipt["terminalBasis"] = reason
                return (receipt, false)
            }
            let currentEpoch = String(try fenceFile.epochUnlocked())
            if command["controllerBinding"] as? String != controller || command["providerInstance"] as? String != providerInstance ||
               command["journalInstanceId"] as? String != journalInstance || command["epoch"] as? String != currentEpoch {
                return rejected("identity_or_epoch_rejected")
            }
            if (Int(try scalar("SELECT COUNT(*) FROM inputs")) ?? 10000) >= 10000 { return rejected("journal_capacity") }
            // Historical unknown receipts remain in the complete proof. Engine must
            // independently close their producer before it can acquire this lane.
            // They are not work executing in this new provider process.
            if try entries().contains(where: { row in
                guard row["outcome"] as? String == "in_flight" else { return false }
                guard let owner = row["providerInstance"] as? String,
                      let instance = UUID(uuidString: owner) else { return true }
                return instance == UUID(uuidString: providerInstance)
            }) { return rejected("native_lane_busy") }
            return try transaction {
                receipt["seq"] = try event("admitted", receipt)
                try execute("INSERT INTO inputs VALUES(?,?,?,?)", [id, hash, wire, String(decoding: try jsonBytes(receipt), as: UTF8.self)])
                return (receipt, true)
            }
        }
    }

    /// Atomically recheck the local fence, persist a step, then hand it to XCTest.
    /// The file lock is released after submission, not after the asynchronous completion.
    func dispatch(_ admitted: [String: Any], activeContact: Bool, body: () throws -> Void) throws -> Bool {
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked {
            guard admitted["epoch"] as? String == String(try fenceFile.epochUnlocked()) else { return false }
            _ = try update(admitted, kind: "dispatching", changes: ["activeContact": activeContact])
            try body()
            return true
        }
    }
    func progress(_ admitted: [String: Any], activeContact: Bool) throws {
        lock.lock(); defer { lock.unlock() }
        try fenceFile.locked { _ = try update(admitted, kind: "completion", changes: ["activeContact": activeContact]) }
    }
    func finish(_ admitted: [String: Any], outcome: String, basis: String, partial: Bool = false) throws -> [String: Any] {
        guard ["rejected_before_effect", "native_settled_ok", "native_settled_error"].contains(outcome) else { throw ViloxError.invalid("terminal outcome") }
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked {
            try update(admitted, kind: "finished", changes: ["outcome": outcome, "terminalBasis": basis, "activeContact": false, "partial": partial])
        }
    }
    func fence(_ epoch: String) throws -> [String: Any] {
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked {
            guard !broken, let next = UInt64(epoch), next >= (try fenceFile.epochUnlocked()) else { throw ViloxError.invalid("epoch rollback or journal disabled") }
            do {
                try fenceFile.writeUnlocked(next)
                _ = try transaction { try event("fence", ["epoch": epoch]) }
                return try proofUnlocked()
            } catch { broken = true; throw error }
        }
    }
    private func entries() throws -> [[String: Any]] {
        let stmt = try statement("SELECT body FROM inputs ORDER BY rowid", [])
        defer { sqlite3_finalize(stmt) }
        var rows: [[String: Any]] = []
        var result = sqlite3_step(stmt)
        while result == SQLITE_ROW {
            rows.append(try jsonObject(Data(String(cString: sqlite3_column_text(stmt, 0)).utf8)))
            result = sqlite3_step(stmt)
        }
        guard result == SQLITE_DONE else { throw ViloxError.invalid("journal read incomplete") }
        return rows
    }
    private func proofUnlocked() throws -> [String: Any] {
        guard !broken, try scalar("PRAGMA integrity_check") == "ok" else { throw ViloxError.invalid("journal integrity") }
        let rows = try entries()
        var result: [String: Any] = ["journalInstanceId": journalInstance, "providerInstance": providerInstance,
            "fenceEpoch": String(try fenceFile.epochUnlocked()), "fenceSeq": try scalar("SELECT COALESCE(MAX(seq),0) FROM events"),
            "complete": true, "atomicFence": true, "uniquePath": true, "entries": rows,
            "checksum": ""]
        result["checksum"] = journalChecksum(result)
        return result
    }
    func proof() throws -> [String: Any] {
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked { try proofUnlocked() }
    }

    /// Only the synchronous request validator may use this read-only proof.
    /// The journal lock and fence-file lock cover identity, completeness and
    /// historical ID absence together; no receipt or journal row is created.
    func provesNotAdmitted(_ command: [String: Any], validate: (String, Any) throws -> Void) throws -> Bool {
        lock.lock(); defer { lock.unlock() }
        return try fenceFile.locked {
            guard command["controllerBinding"] as? String == controller,
                  command["providerInstance"] as? String == providerInstance,
                  command["journalInstanceId"] as? String == journalInstance else { return false }
            // Audit raw rows on this exceptional path. Neither a valid JSON
            // object nor a filtered proof establishes receipt completeness.
            var admissions: [String: [String: Any]] = [:]
            let events = try statement("SELECT body FROM events WHERE kind='admitted' ORDER BY seq", [])
            defer { sqlite3_finalize(events) }
            var step = sqlite3_step(events)
            while step == SQLITE_ROW {
                guard let raw = sqlite3_column_text(events, 0) else { throw ViloxError.invalid("journal admission body") }
                let row = try jsonObject(Data(String(cString: raw).utf8))
                try validate("Receipt", row)
                let id = try required(row, "inputId")
                guard row["source"] as? String == "device_journal", row["outcome"] as? String == "in_flight",
                      admissions[id] == nil else { throw ViloxError.invalid("journal admission identity") }
                admissions[id] = row
                step = sqlite3_step(events)
            }
            guard step == SQLITE_DONE else { throw ViloxError.invalid("journal admission read incomplete") }
            var ids = Set<String>()
            let rows = try statement("SELECT id,hash,body FROM inputs", [])
            defer { sqlite3_finalize(rows) }
            step = sqlite3_step(rows)
            while step == SQLITE_ROW {
                guard let idBytes = sqlite3_column_text(rows, 0), let hashBytes = sqlite3_column_text(rows, 1),
                      let body = sqlite3_column_text(rows, 2) else { throw ViloxError.invalid("journal receipt body") }
                let id = String(cString: idBytes), hash = String(cString: hashBytes)
                let row = try jsonObject(Data(String(cString: body).utf8))
                try validate("Receipt", row)
                guard let admitted = admissions[id], row["inputId"] as? String == id,
                      row["payloadHash"] as? String == hash, row["source"] as? String == "device_journal" else {
                    throw ViloxError.invalid("journal receipt identity")
                }
                for key in ["inputId", "payloadHash", "epoch", "providerInstance", "journalInstanceId"] {
                    guard try required(row, key) == required(admitted, key) else { throw ViloxError.invalid("journal receipt identity changed") }
                }
                ids.insert(id)
                step = sqlite3_step(rows)
            }
            guard step == SQLITE_DONE, ids == Set(admissions.keys) else { throw ViloxError.invalid("journal receipt read incomplete") }
            let proof = try proofUnlocked()
            try validate("JournalProof", proof)
            guard proof["complete"] as? Bool == true,
                  command["epoch"] as? String == proof["fenceEpoch"] as? String else { return false }
            return !ids.contains(try required(command, "inputId"))
        }
    }
}
