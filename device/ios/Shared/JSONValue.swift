import Foundation
indirect enum JSONValue: Codable, Equatable {
    case string(String), number(Double), bool(Bool), object([String: JSONValue]), array([JSONValue]), null
    init(from decoder: Decoder) throws { let c=try decoder.singleValueContainer();if c.decodeNil(){self = .null}else if let b=try? c.decode(Bool.self){self = .bool(b)}else if let s=try? c.decode(String.self){self = .string(s)}else if let n=try? c.decode(Double.self){self = .number(n)}else if let a=try? c.decode([JSONValue].self){self = .array(a)}else{self = .object(try c.decode([String: JSONValue].self))} }
    func encode(to encoder: Encoder) throws {var c=encoder.singleValueContainer();switch self{case .string(let x):try c.encode(x);case .number(let x):try c.encode(x);case .bool(let x):try c.encode(x);case .object(let x):try c.encode(x);case .array(let x):try c.encode(x);case .null:try c.encodeNil()} }
}
enum ViloxError: Error { case invalid(String) }
func required(_ value:[String:Any],_ key:String)throws->String{guard let s=value[key] as? String,!s.isEmpty else{throw ViloxError.invalid(key)};return s}
func jsonBytes(_ value:Any)throws->Data{try JSONSerialization.data(withJSONObject:value,options:[.sortedKeys])}
func jsonObject(_ data:Data)throws->[String:Any]{guard let v=try JSONSerialization.jsonObject(with:data) as? [String:Any]else{throw ViloxError.invalid("object")};return v}
final class SchemaValidator {
    private let defs: [String: Any]
    private let operations: [String: Any]
    private let deviceOperations: [String: Any]
    init(url: URL) throws {
        let schema = try jsonObject(Data(contentsOf: url))
        guard let defs = schema["$defs"] as? [String: Any], let operations = schema["x-input-operations"] as? [String: Any] else { throw ViloxError.invalid("schema") }
        self.defs = defs
        self.operations = operations
        self.deviceOperations = schema["x-device-operations"] as? [String: Any] ?? [:]
    }
    func validate(_ name: String, _ value: Any) throws {
        let schema: Any?
        if name.hasPrefix("input:") {
            schema = operations[String(name.dropFirst(6))]
        } else if name.hasPrefix("device:") {
            schema = deviceOperations[String(name.dropFirst(7))]
        } else {
            schema = defs[name]
        }
        guard let schema = schema as? [String: Any] else { throw ViloxError.invalid("schema type") }
        try node(schema,value)
    }
    func operationPrefix(_ operation: String) -> String? {
        if operations[operation] != nil { return "input:" }
        if deviceOperations[operation] != nil { return "device:" }
        return nil
    }
    private enum Outcome { case valid, invalid(String) }
    private enum Choice { case one, any }
    private enum Work {
        case node([String: Any], Any)
        case all([Work])
        case allNext([Work], Int)
        case alternatives([[String: Any]], Any, Choice)
        case alternativeNext([[String: Any]], Any, Choice, Int, Int)
        case excluded([String: Any], Any)
        case excludedResult
        case conditional([String: Any], [String: Any]?, [String: Any]?, Any)
        case conditionalResult([String: Any]?, [String: Any]?, Any)
    }
    private func node(_ schema: [String: Any], _ value: Any) throws {
        // Schema references and combinators do not represent payload depth.
        // Continuations keep recursive trees and branch matching on this work
        // stack without imposing another limit on the already captured JSON.
        var pending: [Work] = [.node(schema, value)]
        var outcome: Outcome = .valid
        while let work = pending.popLast() {
            switch work {
            case .node(let schema, let value):
                if let ref = schema["$ref"] as? String {
                    guard let name = ref.split(separator: "/").last,
                          let target = defs[String(name)] as? [String: Any] else { throw ViloxError.invalid("schema reference") }
                    pending.append(.node(target, value))
                } else {
                    do { pending.append(.all(try constraints(schema, value))) }
                    catch ViloxError.invalid(let reason) { outcome = .invalid(reason) }
                }
            case .all(let parts):
                if let first = parts.first {
                    pending.append(.allNext(parts, 1))
                    pending.append(first)
                } else { outcome = .valid }
            case .allNext(let parts, let next):
                if case .invalid = outcome { continue }
                if next < parts.count {
                    pending.append(.allNext(parts, next + 1))
                    pending.append(parts[next])
                }
            case .alternatives(let variants, let value, let choice):
                if let first = variants.first {
                    pending.append(.alternativeNext(variants, value, choice, 1, 0))
                    pending.append(.node(first, value))
                } else { outcome = .invalid(choice == .one ? "protocol variant" : "protocol union") }
            case .alternativeNext(let variants, let value, let choice, let next, let previousMatches):
                var matches = previousMatches
                if case .valid = outcome { matches += 1 }
                if choice == .any && matches > 0 { outcome = .valid }
                else if choice == .one && matches > 1 { outcome = .invalid("protocol variant") }
                else if next < variants.count {
                    pending.append(.alternativeNext(variants, value, choice, next + 1, matches))
                    pending.append(.node(variants[next], value))
                } else {
                    outcome = matches == 1 ? .valid : .invalid(choice == .one ? "protocol variant" : "protocol union")
                }
            case .excluded(let schema, let value):
                pending.append(.excludedResult)
                pending.append(.node(schema, value))
            case .excludedResult:
                if case .valid = outcome { outcome = .invalid("protocol excluded value") }
                else { outcome = .valid }
            case .conditional(let condition, let yes, let no, let value):
                pending.append(.conditionalResult(yes, no, value))
                pending.append(.node(condition, value))
            case .conditionalResult(let yes, let no, let value):
                let branch: [String: Any]?
                if case .valid = outcome { branch = yes } else { branch = no }
                if let branch { pending.append(.node(branch, value)) }
                else { outcome = .valid }
            }
        }
        if case .invalid(let reason) = outcome { throw ViloxError.invalid(reason) }
    }
    private func constraints(_ schema: [String: Any], _ value: Any) throws -> [Work] {
        var work: [Work] = []
        if let constant = schema["const"] as? NSObject, !constant.isEqual(value) {
            throw ViloxError.invalid("constant")
        }
        if let variants = schema["oneOf"] as? [[String: Any]] {
            work.append(.alternatives(variants, value, .one))
        }
        if let parts = schema["allOf"] as? [[String: Any]] {
            work += parts.map { .node($0, value) }
        }
        if let parts = schema["anyOf"] as? [[String: Any]] { work.append(.alternatives(parts, value, .any)) }
        if let excluded = schema["not"] as? [String: Any] { work.append(.excluded(excluded, value)) }
        if let condition = schema["if"] as? [String: Any] {
            work.append(.conditional(condition, schema["then"] as? [String: Any], schema["else"] as? [String: Any], value))
        }
        if let allowed = schema["enum"] as? [NSObject], !allowed.contains(where: { $0.isEqual(value) }) { throw ViloxError.invalid("enum") }
        if let required = schema["required"] as? [String] {
            guard let object = value as? [String: Any], required.allSatisfy({object[$0] != nil}) else { throw ViloxError.invalid("required field") }
        }
        var kind = schema["type"] as? String
        if kind == nil, schema["properties"] != nil, value is [String: Any] { kind = "object" }
        switch kind {
        case "object":
            guard let object = value as? [String: Any] else { throw ViloxError.invalid("object") }
            if let min = schema["minProperties"] as? Int, object.count < min { throw ViloxError.invalid("empty object") }
            let properties = schema["properties"] as? [String: [String: Any]] ?? [:]
            for key in object.keys.sorted() {
                let item = object[key]!
                if let property = properties[key] { work.append(.node(property, item)) }
                else if let extra = schema["additionalProperties"] as? [String: Any] { work.append(.node(extra, item)) }
                else if schema["additionalProperties"] as? Bool == false { throw ViloxError.invalid("unknown field") }
            }
        case "array":
            guard let array = value as? [Any], let item = schema["items"] as? [String: Any] else { throw ViloxError.invalid("array") }
            if let min = schema["minItems"] as? Int, array.count < min { throw ViloxError.invalid("array count") }
            if let max = schema["maxItems"] as? Int, array.count > max { throw ViloxError.invalid("array count") }
            work += array.map { .node(item, $0) }
            if schema["uniqueItems"] as? Bool == true {
                for i in array.indices { for j in array.indices where j < i {
                    if let item = array[i] as? NSObject, item.isEqual(array[j]) { throw ViloxError.invalid("duplicate item") }
                } }
            }
        case "string":
            guard let text = value as? String else { throw ViloxError.invalid("string") }
            if let min = schema["minLength"] as? Int, text.unicodeScalars.count < min { throw ViloxError.invalid("length") }
            if let max = schema["maxLength"] as? Int, text.unicodeScalars.count > max { throw ViloxError.invalid("length") }
            if let pattern = schema["pattern"] as? String, text.range(of: pattern, options: .regularExpression) == nil { throw ViloxError.invalid("pattern") }
        case "boolean":
            guard let number = value as? NSNumber, CFGetTypeID(number) == CFBooleanGetTypeID() else { throw ViloxError.invalid("boolean") }
        case "integer", "number":
            guard let number = value as? NSNumber, CFGetTypeID(number) != CFBooleanGetTypeID(), number.doubleValue.isFinite else { throw ViloxError.invalid("number") }
            let n = number.doubleValue
            if schema["type"] as? String == "integer", n.rounded() != n { throw ViloxError.invalid("integer") }
            if let min = schema["minimum"] as? Double, n < min { throw ViloxError.invalid("minimum") }
            if let max = schema["maximum"] as? Double, n > max { throw ViloxError.invalid("maximum") }
        default: break
        }
        return work
    }
}
