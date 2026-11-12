// Compile with swiftc; packaged by the Engine integration, never at run time.
// SystemConfiguration is the only production proxy configuration writer.
import Foundation
import SystemConfiguration
import Darwin
import CoreImage
import AppKit
import Security
import CryptoKit

enum Failure: Error { case message(String) }
func fail(_ message: String) throws -> Never { throw Failure.message(message) }
func emit(_ value: Any) throws {
    let data = try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
    FileHandle.standardOutput.write(data)
    FileHandle.standardOutput.write(Data([10]))
}
func input() throws -> [String: Any] {
    guard let value = try JSONSerialization.jsonObject(with: FileHandle.standardInput.readDataToEndOfFile()) as? [String: Any] else { try fail("invalid JSON") }
    return value
}
func hostID() throws -> String {
    var bytes: uuid_t = (0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0)
    var deadline = timespec(tv_sec: 1, tv_nsec: 0)
    guard gethostuuid(&bytes, &deadline) == 0 else { try fail("host UUID unavailable") }
    return UUID(uuid: bytes).uuidString
}
func snapshot(_ prefs: SCPreferences) throws -> [String: Any] {
    guard let set = SCNetworkSetCopyCurrent(prefs), let id = SCNetworkSetGetSetID(set),
          let services = SCNetworkSetCopyServices(set) as? [SCNetworkService],
          let dynamic = SCDynamicStoreCreate(nil,"dev.vilox.proxy.read" as CFString,nil,nil) else { try fail("network set unavailable") }
    var rows: [[String: Any]] = []
    for service in services {
        guard let rawID = SCNetworkServiceGetServiceID(service), let proto = SCNetworkServiceCopyProtocol(service,kSCNetworkProtocolTypeProxies) else { try fail("proxy protocol unavailable") }
        let serviceID = rawID as String
        let interface = SCNetworkServiceGetInterface(service).flatMap { SCNetworkInterfaceGetBSDName($0) } as String? ?? ""
        let applied = SCDynamicStoreCopyValue(dynamic,"Setup:/Network/Service/\(serviceID)/Proxies" as CFString)
        rows.append(["id":serviceID,"name":SCNetworkServiceGetName(service) as String? ?? "", "interface":interface,
                     "enabled":SCNetworkServiceGetEnabled(service),"proxiesEnabled":SCNetworkProtocolGetEnabled(proto),
                     "proxies":SCNetworkProtocolGetConfiguration(proto) as Any? ?? NSNull(),"appliedProxies":applied ?? NSNull()])
    }
    rows.sort { ($0["id"] as! String) < ($1["id"] as! String) }
    var primary = Set<String>()
    var routes: [[String: String]] = []
    for family in ["IPv4","IPv6"] {
        guard let value = SCDynamicStoreCopyValue(dynamic,"State:/Network/Global/\(family)" as CFString) else { continue }
        guard let state = value as? [String:Any], let serviceID = state["PrimaryService"] as? String, !serviceID.isEmpty,
              let interface = state["PrimaryInterface"] as? String, !interface.isEmpty else { try fail("primary route fact unavailable: \(family)") }
        primary.insert(serviceID)
        routes.append(["family":family,"serviceId":serviceID,"interface":interface])
    }
    return ["hostId":try hostID(),"uid":getuid(),"setId":id,"services":rows,"primaryRoutes":routes,"primaryServices":primary.sorted(),
            "effectiveProxies":SCDynamicStoreCopyProxies(dynamic) as Any? ?? NSNull()]
}
func configuration(_ value: [String:Any]) -> NSDictionary {
    var copy = value
    if let rows = copy["services"] as? [[String:Any]] {
        copy["services"] = rows.map { row -> [String:Any] in var r = row; r.removeValue(forKey:"appliedProxies"); return r }
    }
    return copy as NSDictionary
}
func fixturePath(_ raw: String) throws -> String {
    // The fixture route is confined to a fresh private temporary directory.
    let path = URL(fileURLWithPath:raw).standardized.path
    let tmp = URL(fileURLWithPath:NSTemporaryDirectory()).resolvingSymlinksInPath().path
    let parent = URL(fileURLWithPath:path).deletingLastPathComponent().resolvingSymlinksInPath().path
    guard raw == path, parent.hasPrefix(tmp+"/"), URL(fileURLWithPath:path).lastPathComponent == "preferences.plist" else { try fail("fixture path must be private temporary preferences.plist") }
    return path
}

struct ApprovedTransaction {
    let planID: String
    let planHash: String
    let bindingHash: String
    let operation: String
    let serviceIDs: [String]
    let allowInteraction: Bool
    var prompt: String {
        "Vilox: \(operation) shared Mac network proxy settings. This affects all Apps and simulators using services \(serviceIDs.joined(separator:", ")). Plan \(planID); plan hash \(planHash); binding \(bindingHash)."
    }
}

func sameJSON(_ a:Any, _ b:Any) -> Bool {
    NSDictionary(dictionary:["v":a]).isEqual(to:["v":b])
}
func planConfiguration(_ value:[String:Any]) -> NSDictionary {
    var copy = configuration(value) as! [String:Any]
    copy.removeValue(forKey:"effectiveProxies")
    return copy as NSDictionary
}
func approvedTransaction(_ request:[String:Any]) throws -> ApprovedTransaction {
    guard let a = request["authorization"] as? [String:Any],
          let encoded = a["plan"] as? String, let raw = Data(base64Encoded:encoded),
          let hash = a["planHash"] as? String, SHA256.hash(data:raw).map({String(format:"%02x",$0)}).joined() == hash,
          let p = try JSONSerialization.jsonObject(with:raw) as? [String:Any], p["hash"] as? String == "",
          let id = p["id"] as? String, !id.isEmpty, p["scope"] as? String == "shared-mac-host",
          let binding = p["binding"] as? [String:Any], binding["runtimeKind"] as? String == "simulator",
          let bindingHash = p["bindingHash"] as? String, bindingHash.count == 64,
          bindingHash == a["bindingHash"] as? String,
          let op = a["operation"] as? String, ["apply","restore"].contains(op),
          let interaction = a["allowInteraction"] as? NSNumber, CFGetTypeID(interaction) == CFBooleanGetTypeID(),
          let original = p["original"] as? [String:Any],
          let expected = request["expected"] as? [String:Any],
          let deltas = p["changes"] as? [[String:Any]], !deltas.isEmpty,
          let changes = request["changes"] as? [[String:Any]],
          var rows = original["services"] as? [[String:Any]],
          let primary = original["primaryServices"] as? [String], !primary.isEmpty else {try fail("IOS_PROXY_AUTHORIZATION_INVALID")}
    var ids = Set<String>(), inverse:[[String:Any]] = []
    for c in deltas {
        guard let service = c["serviceId"] as? String, ids.insert(service).inserted,
              let index = rows.firstIndex(where:{$0["id"] as? String == service}),
              let before = c["before"], let after = c["after"], let originalProxy = rows[index]["proxies"], after is NSNull || after is [String:Any],
              let beforeEnabled = c["beforeEnabled"] as? Bool, let afterEnabled = c["afterEnabled"] as? Bool,
              sameJSON(originalProxy, before), rows[index]["proxiesEnabled"] as? Bool == beforeEnabled else {try fail("IOS_PROXY_AUTHORIZATION_DELTA_INVALID")}
        rows[index]["proxies"] = after; rows[index]["proxiesEnabled"] = afterEnabled
        inverse.append(["serviceId":service,"beforeEnabled":afterEnabled,"before":after,"afterEnabled":beforeEnabled,"after":before])
    }
    guard ids.count == primary.count, ids == Set(primary) else {try fail("IOS_PROXY_AUTHORIZATION_SERVICES_INVALID")}
    var desired = original; desired["services"] = rows
    guard sameJSON(changes, op == "apply" ? deltas : inverse),
          planConfiguration(expected).isEqual(planConfiguration(op == "apply" ? original : desired)) else {try fail("IOS_PROXY_AUTHORIZATION_TRANSACTION_MISMATCH")}
    return ApprovedTransaction(planID:id,planHash:hash,bindingHash:bindingHash,operation:op,serviceIDs:ids.sorted(),allowInteraction:interaction.boolValue)
}

func authorizationCode(_ status:OSStatus) -> String {
    switch status {
    case errAuthorizationCanceled: return "IOS_PROXY_AUTHORIZATION_CANCELLED"
    case errAuthorizationDenied: return "IOS_PROXY_AUTHORIZATION_DENIED"
    case errAuthorizationInteractionNotAllowed: return "IOS_PROXY_AUTHORIZATION_INTERACTION_NOT_ALLOWED"
    default: return "IOS_PROXY_AUTHORIZATION_\(status)"
    }
}

func copyNetworkRights(_ authorization:AuthorizationRef, prompt:String) -> OSStatus {
    // configd itself may request interaction during Lock/Commit/Apply. This is
    // called only for an explicitly approved human transaction, never cleanup.
    let bytes = Array(prompt.utf8)
    return "system.services.systemconfiguration.network".withCString { right in
        kAuthorizationEnvironmentPrompt.withCString { name in
            bytes.withUnsafeBytes { text in
                var item = AuthorizationItem(name:right,valueLength:0,value:nil,flags:0)
                var environment = AuthorizationItem(name:name,valueLength:bytes.count,value:UnsafeMutableRawPointer(mutating:text.baseAddress),flags:0)
                return withUnsafeMutablePointer(to:&item) { itemPointer in
                    withUnsafeMutablePointer(to:&environment) { envPointer in
                        var rights = AuthorizationRights(count:1,items:itemPointer)
                        var env = AuthorizationEnvironment(count:1,items:envPointer)
                        return AuthorizationCopyRights(authorization,&rights,&env,[.interactionAllowed,.extendRights],nil)
                    }
                }
            }
        }
    }
}

// A bounded writer owns its AuthorizationRef and original configuration until
// explicit close or stdin EOF. There is no request timeout that can kill it
// between Commit and Apply. Unknown effects remain in the fsynced journal.
func transactionRun() throws {
    guard let firstLine = readLine(), let firstData = firstLine.data(using:.utf8),
          let first = try JSONSerialization.jsonObject(with:firstData) as? [String:Any],
          first["operation"] as? String == "apply", let request = first["request"] as? [String:Any],
          let journalPath = first["journalPath"] as? String else {try fail("IOS_PROXY_TRANSACTION_INVALID")}
    let approval = try approvedTransaction(request)
    guard approval.operation == "apply", approval.allowInteraction,
          let a = request["authorization"] as? [String:Any], let raw = a["plan"] as? String,
          let planData = Data(base64Encoded:raw), let plan = try JSONSerialization.jsonObject(with:planData) as? [String:Any],
          let original = plan["original"] as? [String:Any], let binding = plan["binding"] as? [String:Any],
          original["hostId"] as? String == (try hostID()), (original["uid"] as? NSNumber)?.uint32Value == getuid(),
          let rootChanges = plan["changes"] as? [[String:Any]],
          let baseAddress = binding["proxyAddress"] as? String,
          let baseURL = URL(string:"http://"+baseAddress), let allowedHost = baseURL.host else {try fail("IOS_PROXY_TRANSACTION_INVALID")}
    let journalURL = URL(fileURLWithPath:journalPath).standardizedFileURL
    let root = journalURL.deletingLastPathComponent()
    guard journalURL.path == journalPath, root.resolvingSymlinksInPath().path == root.path,
          journalURL.lastPathComponent == approval.planID+".transaction.json",
          !FileManager.default.fileExists(atPath:journalPath),
          let attrs = try? FileManager.default.attributesOfItem(atPath:root.path),
          (attrs[.ownerAccountID] as? NSNumber)?.uint32Value == getuid(),
          ((attrs[.posixPermissions] as? NSNumber)?.intValue ?? 0) & 0o077 == 0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_INVALID")}
    var journal:[String:Any] = ["plan":plan,"planHash":approval.planHash,"state":"authorizing","original":original]
    func persist() throws {
        let data = try JSONSerialization.data(withJSONObject:journal,options:[.sortedKeys])
        let temporary = root.appendingPathComponent(".transaction-"+UUID().uuidString).path
        let fd = open(temporary,O_CREAT|O_EXCL|O_WRONLY,0o600)
        guard fd >= 0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_UNAVAILABLE")}
        defer {close(fd);unlink(temporary)}
        try data.withUnsafeBytes { bytes in
            var offset = 0
            while offset < bytes.count {
                let count = write(fd,bytes.baseAddress!.advanced(by:offset),bytes.count-offset)
                guard count > 0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_WRITE")}
                offset += count
            }
        }
        guard fsync(fd)==0, rename(temporary,journalPath)==0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_SYNC")}
        let dir = open(root.path,O_RDONLY);guard dir >= 0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_SYNC")}
        defer {close(dir)}
        guard fsync(dir)==0 else {try fail("IOS_PROXY_TRANSACTION_JOURNAL_SYNC")}
    }
    try persist()
    var authorization:AuthorizationRef?
    let created = AuthorizationCreate(nil,nil,[],&authorization)
    guard created == errAuthorizationSuccess, let authorization else {
        journal["state"]="rejected";journal["errorCode"]=authorizationCode(created);try persist()
        try emit(["outcome":"rejected","code":authorizationCode(created)]);return
    }
    defer {AuthorizationFree(authorization,[])}
    let status = copyNetworkRights(authorization,prompt:approval.prompt)
    guard status == errAuthorizationSuccess else {
        journal["state"]="rejected";journal["errorCode"]=authorizationCode(status);try persist()
        try emit(["outcome":"rejected","code":authorizationCode(status)]);return
    }
    var owned = original
    var desired = original
    func ownedEqual(_ actual:[String:Any],_ expected:[String:Any]) -> Bool {
        guard actual["hostId"] as? String == expected["hostId"] as? String,
              sameJSON(actual["uid"]!,expected["uid"]!),
              let rows=actual["services"] as? [[String:Any]],let before=expected["services"] as? [[String:Any]] else {return false}
        return approval.serviceIDs.allSatisfy { id in
            guard let a=rows.first(where:{$0["id"] as? String==id}),let b=before.first(where:{$0["id"] as? String==id}) else {return false}
            return sameJSON(a["proxies"]!,b["proxies"]!) && sameJSON(a["proxiesEnabled"]!,b["proxiesEnabled"]!)
        }
    }
    func originalReadback(_ current:[String:Any]) -> Bool {
        guard ownedEqual(current,original),let rows=current["services"] as? [[String:Any]],let before=original["services"] as? [[String:Any]] else {return false}
        return approval.serviceIDs.allSatisfy { id in
            guard let actual=rows.first(where:{$0["id"] as? String==id}),let expected=before.first(where:{$0["id"] as? String==id}) else {return false}
            let applied = (expected["proxiesEnabled"] as? Bool == true) ? expected["proxies"]! : NSNull()
            return sameJSON(actual["appliedProxies"]!,applied)
        }
    }
    func transact(_ expected:[String:Any], _ changes:[[String:Any]], restoring:Bool=false) throws -> [String:Any] {
        guard let prefs = SCPreferencesCreateWithAuthorization(nil,"dev.vilox.proxy.session" as CFString,nil,authorization) else {return ["outcome":"rejected","code":"SC_PREFERENCES_OPEN_\(SCError())"]}
        guard SCPreferencesLock(prefs,false) else {return ["outcome":"rejected","code":"SC_PREFERENCES_LOCK_\(SCError())"]}
        defer {_ = SCPreferencesUnlock(prefs)}
        SCPreferencesSynchronize(prefs)
        let current = try snapshot(prefs)
        guard ownedEqual(current,expected) else {return ["outcome":"rejected","code":"SC_PREFERENCES_CAS_CONFLICT"]}
        if !restoring {
            guard sameJSON(current["setId"]!,original["setId"]!),sameJSON(current["primaryRoutes"]!,original["primaryRoutes"]!),sameJSON(current["primaryServices"]!,original["primaryServices"]!) else {return ["outcome":"rejected","code":"IOS_PROXY_PRIMARY_ROUTE_CHANGED"]}
        }
        guard var rows = current["services"] as? [[String:Any]] else {try fail("IOS_PROXY_TRANSACTION_INVALID")}
        for c in changes {
            guard let id = c["serviceId"] as? String, let i = rows.firstIndex(where:{$0["id"] as? String == id}),
                  let before = c["before"], let after = c["after"], let beforeEnabled = c["beforeEnabled"] as? Bool,
                  let afterEnabled = c["afterEnabled"] as? Bool, sameJSON(rows[i]["proxies"]!,before),
                  rows[i]["proxiesEnabled"] as? Bool == beforeEnabled else {try fail("IOS_PROXY_TRANSACTION_DELTA_INVALID")}
            rows[i]["proxies"]=after;rows[i]["proxiesEnabled"]=afterEnabled
        }
        desired=current;desired["services"]=rows
        journal["state"]="writing";journal["expected"]=expected;journal["desired"]=desired;try persist()
        for c in changes {
            let id=c["serviceId"] as! String, after=c["after"]!, enabled=c["afterEnabled"] as! Bool
            guard let service=SCNetworkServiceCopy(prefs,id as CFString), let proto=SCNetworkServiceCopyProtocol(service,kSCNetworkProtocolTypeProxies),
                  SCNetworkProtocolSetConfiguration(proto,after is NSNull ? nil : (after as! CFDictionary)),
                  SCNetworkProtocolSetEnabled(proto,enabled) else {return ["outcome":"rejected","code":"SC_STAGE_\(SCError())"]}
        }
        guard SCPreferencesCommitChanges(prefs) else {return ["outcome":"unknown","code":"SC_COMMIT_\(SCError())"]}
        guard SCPreferencesApplyChanges(prefs) else {return ["outcome":"unknown","code":"SC_APPLY_\(SCError())"]}
        let readback=try snapshot(prefs)
        guard ownedEqual(readback,desired) else {return ["outcome":"unknown","code":"IOS_PROXY_TRANSACTION_READBACK_CONFLICT"]}
        if restoring && !originalReadback(readback) {return ["outcome":"unknown","code":"IOS_PROXY_RESTORE_READBACK_CONFLICT"]}
        owned=readback;journal["readback"]=readback;journal["state"]="active";try persist()
        return ["outcome":"applied"]
    }
    func restore() throws -> [String:Any] {
        guard let prefs=SCPreferencesCreate(nil,"dev.vilox.proxy.session.read" as CFString,nil) else {try fail("IOS_PROXY_READBACK_UNAVAILABLE")}
        let current=try snapshot(prefs)
        if originalReadback(current) {
            journal["state"]="closed";journal["readback"]=current;try persist();return ["outcome":"applied"]
        }
        guard ownedEqual(current,owned) || ownedEqual(current,desired),
              let currentRows=current["services"] as? [[String:Any]], let originalRows=original["services"] as? [[String:Any]] else {
            journal["state"]="unresolved";journal["errorCode"]="IOS_PROXY_EXTERNAL_CHANGE_PRESERVED";journal["readback"]=current;try persist()
            return ["outcome":"rejected","code":"IOS_PROXY_EXTERNAL_CHANGE_PRESERVED"]
        }
        let changes = try approval.serviceIDs.map { id -> [String:Any] in
            guard let before=currentRows.first(where:{$0["id"] as? String == id}), let after=originalRows.first(where:{$0["id"] as? String == id}) else {try fail("IOS_PROXY_TRANSACTION_DELTA_INVALID")}
            return ["serviceId":id,"before":before["proxies"]!,"beforeEnabled":before["proxiesEnabled"]!,"after":after["proxies"]!,"afterEnabled":after["proxiesEnabled"]!]
        }
        let receipt=try transact(current,changes,restoring:true)
        if receipt["outcome"] as? String == "applied" {journal["state"]="closed";try persist()}
        return receipt
    }
    do {
        let receipt=try transact(request["expected"] as! [String:Any],rootChanges)
        try emit(receipt)
        if receipt["outcome"] as? String != "applied" { _ = try restore();return }
        while let line=readLine() {
            guard let data=line.data(using:.utf8), let message=try JSONSerialization.jsonObject(with:data) as? [String:Any], let op=message["operation"] as? String else {try fail("IOS_PROXY_TRANSACTION_INVALID")}
            if op=="close" {try emit(restore());return}
            if op=="detach" {try emit(restore());continue}
            guard op=="switch", let target=message["target"] as? String, let url=URL(string:"http://"+target), url.host==allowedHost, let port=url.port, port>0,port<=65535,
                  let change=message["swap"] as? [String:Any], let expected=change["expected"] as? [String:Any], let deltas=change["changes"] as? [[String:Any]],
                  Set(deltas.compactMap{$0["serviceId"] as? String})==Set(approval.serviceIDs),deltas.count==approval.serviceIDs.count else {try fail("IOS_PROXY_TRANSACTION_SCOPE_CHANGED")}
            for delta in deltas {
                guard let id=delta["serviceId"] as? String,let base=rootChanges.first(where:{$0["serviceId"] as? String==id}),var after=base["after"] as? [String:Any] else {try fail("IOS_PROXY_TRANSACTION_SCOPE_CHANGED")}
                after["HTTPProxy"]=allowedHost;after["HTTPSProxy"]=allowedHost;after["HTTPPort"]=port;after["HTTPSPort"]=port
                guard sameJSON(after,delta["after"]!), delta["afterEnabled"] as? Bool == true else {try fail("IOS_PROXY_TRANSACTION_SCOPE_CHANGED")}
            }
            try emit(transact(expected,deltas))
        }
        _ = try restore() // EOF, including Engine crash: same CAS path as Close.
    } catch {
        journal["state"]="unresolved";journal["errorCode"]="\(error)";try? persist()
        _ = try? restore()
        throw error
    }
}

func run() throws {
    guard CommandLine.arguments.count >= 2 else { try fail("read | transaction | qr | fixture-{init,read,swap} PATH") }
    let op = CommandLine.arguments[1]
    if op == "transaction" {try transactionRun();return}
    if op == "qr" {
        let value = try input()
        guard let text = value["url"] as? String, let url = URL(string:text), (url.scheme == "http" || url.scheme == "https"), url.host != nil,
              let filter = CIFilter(name:"CIQRCodeGenerator") else { try fail("invalid QR URL") }
        filter.setValue(Data(text.utf8),forKey:"inputMessage");filter.setValue("M",forKey:"inputCorrectionLevel")
        guard let image = filter.outputImage?.transformed(by:CGAffineTransform(scaleX:8,y:8)) else { try fail("QR unavailable") }
        let padded = image.extent.insetBy(dx:-32,dy:-32)
        let white = CIImage(color:CIColor.white).cropped(to:padded)
        guard let paddedCG = CIContext().createCGImage(image.composited(over:white),from:padded) else { try fail("QR padding unavailable") }
        let bitmap = NSBitmapImageRep(cgImage:paddedCG)
        guard let data = bitmap.representation(using:.png,properties:[:]) else { try fail("PNG unavailable") }
        try emit(["png":data.base64EncodedString()]); return
    }
    let fixture = op.hasPrefix("fixture-")
    let prefsID: CFString?
    if fixture {
        guard CommandLine.arguments.count == 3 else { try fail("fixture path required") }
        prefsID = try fixturePath(CommandLine.arguments[2]) as CFString
    } else {
        guard CommandLine.arguments.count == 2 && ["read"].contains(op) else { try fail("invalid operation") }
        prefsID = nil
    }
    let request = op == "read" || op == "fixture-read" ? [:] : try input()
    var approval: ApprovedTransaction?
    if op == "swap" || fixture && request["authorization"] != nil {
        do {approval = try approvedTransaction(request)} catch {
            let code: String
            if case Failure.message(let message) = error {code=message} else {code="IOS_PROXY_AUTHORIZATION_INVALID"}
            try emit(["outcome":"rejected","code":code]);return
        }
    }
    // Fixture-only authorization receipts exercise the same delta validation;
    // the production writer exists only inside transactionRun's Session scope.
    if fixture, let simulated = request["fixtureAuthorizationStatus"] as? Int32 {
        guard approval?.allowInteraction == true else {try fail("fixture authorization approval required")}
        if simulated != errAuthorizationSuccess {try emit(["outcome":"rejected","code":authorizationCode(simulated)]);return}
    }
    let prefs: SCPreferences?
    if fixture {prefs=nil}
    else {prefs=SCPreferencesCreate(nil,"dev.vilox.proxy.preferences" as CFString,nil)}
    if !fixture && prefs == nil {
        try fail("preferences unavailable")
    }
    func read() throws -> [String:Any] {
        if fixture {
            let data = try Data(contentsOf:URL(fileURLWithPath:prefsID! as String))
            guard let value = try PropertyListSerialization.propertyList(from:data,format:nil) as? [String:Any] else { try fail("fixture missing") }
            // Fixtures store null as a marker because plist has no null value.
            func restore(_ v:Any)->Any {
                if let s=v as? String,s=="__fixture_null__" {return NSNull()}
                if let a=v as? [Any] {return a.map(restore)}
                if let d=v as? [String:Any] {return d.mapValues(restore)}
                return v
            }
            return restore(value) as! [String:Any]
        }
        return try snapshot(prefs!)
    }
    func fixtureValue(_ value:Any)->Any {
        if value is NSNull {return "__fixture_null__"}
        if let a=value as? [Any] {return a.map(fixtureValue)}
        if let d=value as? [String:Any] {return d.mapValues(fixtureValue)}
        return value
    }
    if op == "read" || op == "fixture-read" { try emit(read()); return }
    // A transaction lock failure means no write. Commit/apply uncertainty is
    // never called rejected, and the same operation is never retried here.
    var fixtureLock: Int32 = -1
    if fixture {
        fixtureLock = open((prefsID! as String)+".lock",O_CREAT|O_RDWR|O_NOFOLLOW,mode_t(0o600))
        guard fixtureLock >= 0, flock(fixtureLock,LOCK_EX|LOCK_NB) == 0 else {try fail("fixture lock unavailable")}
    } else if !SCPreferencesLock(prefs!,false) { try emit(["outcome":"rejected","code":"SC_PREFERENCES_LOCK_\(SCError())"]);return }
    defer {if fixture { _ = flock(fixtureLock,LOCK_UN);close(fixtureLock) } else { _ = SCPreferencesUnlock(prefs!) }}
    if !fixture {SCPreferencesSynchronize(prefs!)}
    func saveFixture(_ value:[String:Any]) throws {
        let data=try PropertyListSerialization.data(fromPropertyList:fixtureValue(value),format:.binary,options:0)
        // These private Mac fixtures must remain readable by later component
        // processes; a Data Protection class can make a closed plist unreadable.
        let destination = prefsID! as String
        try data.write(to:URL(fileURLWithPath:destination),options:[.atomic])
        try FileManager.default.setAttributes([.posixPermissions:0o600],ofItemAtPath:destination)
    }
    if op == "fixture-init" {
        try saveFixture(request);try emit(["outcome":"applied"]);return
    }
    guard let expected = request["expected"] as? [String:Any], let changes = request["changes"] as? [[String:Any]], !changes.isEmpty else { try fail("invalid swap") }
    let current = try read()
    guard configuration(current).isEqual(configuration(expected)) else { try emit(["outcome":"rejected","code":"SC_PREFERENCES_CAS_CONFLICT"]);return }
    guard var rows = current["services"] as? [[String:Any]] else { try fail("missing services") }
    var changed = Set<String>()
    // Validate every delta before touching even the in-memory preference session.
    for c in changes {
        guard let id = c["serviceId"] as? String, changed.insert(id).inserted,
              let row = rows.first(where:{$0["id"] as? String == id}),
              let beforeEnabled = c["beforeEnabled"] as? Bool, let afterEnabled = c["afterEnabled"] as? Bool,
              let before = c["before"], let after = c["after"], after is NSNull || after is [String:Any],
              row["proxiesEnabled"] as? Bool == beforeEnabled,
              NSDictionary(dictionary:["v":row["proxies"]!]).isEqual(to:["v":before]) else { try emit(["outcome":"rejected","code":"SC_DELTA_INVALID"]);return }
        _ = afterEnabled
    }
    for c in changes {
        let id = c["serviceId"] as! String, after = c["after"]!, enabled = c["afterEnabled"] as! Bool
        if fixture {
            let index = rows.firstIndex(where:{$0["id"] as? String == id})!
            rows[index]["proxies"] = after;rows[index]["proxiesEnabled"] = enabled
            rows[index]["appliedProxies"] = enabled ? after : NSNull()
        } else {
            guard let service = SCNetworkServiceCopy(prefs!,id as CFString),let proto = SCNetworkServiceCopyProtocol(service,kSCNetworkProtocolTypeProxies) else { try fail("pinned service lost") }
            // Staging failures are before persistent effects; discard session.
            if !SCNetworkProtocolSetConfiguration(proto,after is NSNull ? nil : (after as! CFDictionary)) || !SCNetworkProtocolSetEnabled(proto,enabled) {
                try emit(["outcome":"rejected","code":"SC_STAGE_\(SCError())"]);return
            }
        }
    }
    if fixture {
        var updated=current;updated["services"]=rows
        if let primaries=current["primaryServices"] as? [String], let primary=primaries.first,
           let row=rows.first(where:{$0["id"] as? String == primary}) {
          if row["appliedProxies"] is NSNull {updated["effectiveProxies"]=NSNull()}
          else if var effective=row["appliedProxies"] as? [String:Any] {
            let original=current["effectiveProxies"] as? [String:Any] ?? [:]
            var scoped=original["__SCOPED__"] as? [String:Any] ?? [:]
            for route in current["primaryRoutes"] as? [[String:String]] ?? [] {
                if let id=route["serviceId"], let interface=route["interface"], let routed=rows.first(where:{$0["id"] as? String == id}) {
                    scoped[interface]=routed["appliedProxies"]
                }
            }
            effective["__SCOPED__"]=scoped
            for key in ["__SUPPLEMENTAL__","__SERVICES__"] {effective[key]=original[key]}
            updated["effectiveProxies"]=effective
          }
        }
        try saveFixture(updated)
        try emit(["outcome":"applied"]);return
    }
    if !SCPreferencesCommitChanges(prefs!) {try emit(["outcome":"unknown","code":"SC_COMMIT_\(SCError())"]);return}
    if !SCPreferencesApplyChanges(prefs!) {try emit(["outcome":"unknown","code":"SC_APPLY_\(SCError())"]);return}
    try emit(["outcome":"applied"])
}
do {try run()} catch {FileHandle.standardError.write(Data("\(error)\n".utf8));exit(1)}
