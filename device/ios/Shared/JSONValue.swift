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
    init(url: URL) throws {
        let schema = try jsonObject(Data(contentsOf: url))
        guard let defs = schema["$defs"] as? [String: Any], let operations = schema["x-input-operations"] as? [String: Any] else { throw ViloxError.invalid("schema") }
        self.defs = defs; self.operations = operations
    }
    func validate(_ name: String, _ value: Any) throws {
        let schema = name.hasPrefix("input:") ? operations[String(name.dropFirst(6))] : defs[name]
        guard let schema = schema as? [String: Any] else { throw ViloxError.invalid("schema type") }
        try node(schema,value,0)
    }
    private func node(_ schema: [String: Any], _ value: Any, _ depth: Int) throws {
        guard depth <= 64 else { throw ViloxError.invalid("protocol nesting") }
        if let ref = schema["$ref"] as? String {
            guard let target = defs[String(ref.split(separator: "/").last!)] as? [String: Any] else { throw ViloxError.invalid("schema reference") }
            try node(target,value,depth+1);return
        }
        if let constant = schema["const"] as? NSObject, !constant.isEqual(value) {
            throw ViloxError.invalid("constant")
        }
        if let variants = schema["oneOf"] as? [[String: Any]] {
            var matches = 0
            for variant in variants { do { try node(variant,value,depth+1); matches += 1 } catch {} }
            guard matches == 1 else { throw ViloxError.invalid("protocol variant") }
        }
        if let required = schema["required"] as? [String] {
            guard let object = value as? [String: Any], required.allSatisfy({object[$0] != nil}) else { throw ViloxError.invalid("required field") }
        }
        switch schema["type"] as? String {
        case "object":
            guard let object = value as? [String: Any] else { throw ViloxError.invalid("object") }
            if let min = schema["minProperties"] as? Int, object.count < min { throw ViloxError.invalid("empty object") }
            let properties = schema["properties"] as? [String: [String: Any]] ?? [:]
            for (key,item) in object {
                if let property = properties[key] { try node(property,item,depth+1) }
                else if let extra = schema["additionalProperties"] as? [String: Any] { try node(extra,item,depth+1) }
                else if schema["additionalProperties"] as? Bool == false { throw ViloxError.invalid("unknown field") }
            }
        case "array":
            guard let array = value as? [Any], let item = schema["items"] as? [String: Any] else { throw ViloxError.invalid("array") }
            if let min = schema["minItems"] as? Int, array.count < min { throw ViloxError.invalid("array count") }
            if let max = schema["maxItems"] as? Int, array.count > max { throw ViloxError.invalid("array count") }
            for value in array { try node(item,value,depth+1) }
        case "string":
            guard let text = value as? String else { throw ViloxError.invalid("string") }
            if let min = schema["minLength"] as? Int, text.unicodeScalars.count < min { throw ViloxError.invalid("length") }
            if let max = schema["maxLength"] as? Int, text.unicodeScalars.count > max { throw ViloxError.invalid("length") }
            if let allowed = schema["enum"] as? [String], !allowed.contains(text) { throw ViloxError.invalid("enum") }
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
    }
}
