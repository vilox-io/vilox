import Foundation

enum NativeActFailureError: Error {
    case code(String)
    var code: String { switch self { case .code(let code): return code } }
}

/// Portable IR over one frozen native hierarchy. Missing facts stay unknown;
/// they cannot become a false predicate and accidentally establish uniqueness.
final class NativeSelector {
    private enum Truth { case yes, no, unknown }
    private struct Node { let value: [String: Any]; let parent: Int }
    struct ReadMatch { let node: [String: Any]; let certain: Bool }
    struct ReadPlan { let nativeFields: Set<String>; let requiresHostEvaluation: Bool }
    private var nodes: [Node] = []
    private let current: () throws -> Void
    private var work = 0

    static func validate(_ selector: [String: Any]) throws {
        var count = 0
        func walk(_ value: Any, _ depth: Int) throws {
            if let object = value as? [String: Any] {
                count += 1
                guard depth <= 16, count <= 128, object["nodeId"] == nil,
                      object["mode"] as? String != "regex" else { throw NativeActFailureError.code("INVALID_REQUEST") }
                for item in object.values { try walk(item, depth + 1) }
            } else if let array = value as? [Any] { for item in array { try walk(item, depth) } }
        }
        try walk(selector, 0)
    }

    // Schema validation owns the read IR shape; action admission's restrictions
    // do not apply here. Walk every branch before I/O, including negative filters.
    static func readPlan(_ selector: [String: Any]) -> ReadPlan {
        // Identity/type capture and package/nodeId projection do not depend on
        // requested attributes. Missing type-derived facts still stay unknown.
        let names: Set<String> = ["text", "label", "placeholder", "visible", "clickable", "checked", "focused", "selected"]
        var result = Set<String>()
        var requiresHostEvaluation = false
        func visit(_ value: Any) {
            if let object = value as? [String: Any] {
                if object["nodeId"] != nil || object["mode"] as? String == "regex" { requiresHostEvaluation = true }
                result.formUnion(object.keys.filter { names.contains($0) })
                for (key, child) in object {
                    if key == "hasText" || key == "hasNotText" { result.insert("text") }
                    visit(child)
                }
            } else if let array = value as? [Any] { for child in array { visit(child) } }
        }
        visit(selector)
        return ReadPlan(nativeFields: result, requiresHostEvaluation: requiresHostEvaluation)
    }

    init(tree: [[String: Any]], current: @escaping () throws -> Void) throws {
        self.current = current
        func flatten(_ tree: [[String: Any]], _ parent: Int, _ depth: Int) throws {
            guard depth < 100 else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
            for value in tree {
                try current()
                guard nodes.count < 10000, let children = value["children"] as? [[String: Any]] else {
                    throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE")
                }
                let index = nodes.count
                nodes.append(Node(value: value, parent: parent))
                try flatten(children, index, depth + 1)
            }
        }
        try flatten(tree, -1, 0)
    }

    private func tick() throws {
        try current(); work += 1
        guard work <= 1_000_000 else { throw NativeActFailureError.code("INVALID_REQUEST") }
    }
    private func and(_ a: Truth, _ b: Truth) -> Truth {
        a == .no || b == .no ? .no : a == .unknown || b == .unknown ? .unknown : .yes
    }
    private func or(_ a: Truth, _ b: Truth) -> Truth {
        a == .yes || b == .yes ? .yes : a == .unknown || b == .unknown ? .unknown : .no
    }
    private func negate(_ value: Truth) -> Truth { value == .yes ? .no : value == .no ? .yes : .unknown }
    private func readableText(_ index: Int) -> Bool {
        let node = nodes[index].value
        return node["text"] is String && !(node["unavailableFields"] as? [String] ?? []).contains("text") &&
            !["protected", "unknown"].contains(node["inputProtection"] as? String ?? "")
    }
    private func text(_ value: String, _ matcher: Any, contains: Bool = false) throws -> Truth {
        func matches(_ literal: String, _ contains: Bool) -> Truth {
            // Swift String equality normalizes canonically equivalent Unicode.
            // The portable literal contract compares the actual UTF-16 text.
            let matched = contains ? (value as NSString).range(of: literal, options: .literal).location != NSNotFound : value.utf16.elementsEqual(literal.utf16)
            return matched ? .yes : .no
        }
        if let literal = matcher as? String { return matches(literal, contains) }
        guard let matcher = matcher as? [String: Any], matcher["mode"] as? String == "contains",
              let literal = matcher["value"] as? String else { throw NativeActFailureError.code("INVALID_REQUEST") }
        return matches(literal, true)
    }
    private func descendants(_ parent: Int, _ domain: [Int]) throws -> [Int] {
        try domain.filter { index in
            var cursor = nodes[index].parent
            while cursor >= 0 && cursor != parent { try tick(); cursor = nodes[cursor].parent }
            return cursor == parent
        }
    }
    func resolve(_ selector: [String: Any]) throws -> [[String: Any]] {
        try Self.validate(selector)
        let domain = Array(nodes.indices)
        let values = try evaluate(selector, domain, 0)
        guard !values.values.contains(.unknown) else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
        return domain.filter { values[$0] == .yes }.map { nodes[$0].value }
    }
    // Planning keeps unknown candidates. Only the ordinary final resolver may
    // decide whether the captured facts prove matches, ambiguity or absence.
    // The caller selects this interpreter only for supported read plans.
    func potentialMatches(_ selector: [String: Any]) throws -> [ReadMatch] {
        let domain = Array(nodes.indices)
        let values = try evaluate(selector, domain, 0)
        return domain.filter { values[$0] != .no }.map { ReadMatch(node: nodes[$0].value, certain: values[$0] == .yes) }
    }
    private func evaluate(_ selector: [String: Any], _ domain: [Int], _ depth: Int) throws -> [Int: Truth] {
        try tick()
        guard depth <= 8 else { throw NativeActFailureError.code("INVALID_REQUEST") }
        var output: [Int: Truth] = [:]
        switch selector["kind"] as? String ?? "" {
        case "and", "or":
            guard let branches = selector["locators"] as? [[String: Any]] else { throw NativeActFailureError.code("INVALID_REQUEST") }
            let conjunction = selector["kind"] as? String == "and"
            for index in domain { output[index] = conjunction ? .yes : .no }
            for branch in branches {
                let matches = try evaluate(branch, domain, depth + 1)
                for index in domain { try tick(); output[index] = conjunction ? and(output[index]!, matches[index]!) : or(output[index]!, matches[index]!) }
            }
        case "nth":
            guard let locator = selector["locator"] as? [String: Any], let requested = selector["index"] as? Int else { throw NativeActFailureError.code("INVALID_REQUEST") }
            let base = try evaluate(locator, domain, depth + 1)
            if base.values.contains(.unknown) {
                for index in domain { output[index] = base[index] == .no ? .no : .unknown }
            } else {
                let matches = domain.filter { base[$0] == .yes }
                let offset = requested < 0 ? matches.count + requested : requested
                let selected = matches.indices.contains(offset) ? matches[offset] : -1
                for index in domain { output[index] = index == selected ? .yes : .no }
            }
        case "descendant":
            guard let ancestor = selector["ancestor"] as? [String: Any], let locator = selector["locator"] as? [String: Any] else { throw NativeActFailureError.code("INVALID_REQUEST") }
            let parents = try evaluate(ancestor, domain, depth + 1), base = try evaluate(locator, domain, depth + 1)
            for index in domain {
                var cursor = nodes[index].parent, found = Truth.no
                while cursor >= 0 { try tick(); found = or(found, parents[cursor] ?? .no); cursor = nodes[cursor].parent }
                output[index] = and(base[index]!, found)
            }
        case "filter":
            guard let locator = selector["locator"] as? [String: Any] else { throw NativeActFailureError.code("INVALID_REQUEST") }
            let base = try evaluate(locator, domain, depth + 1)
            for index in domain {
                var value = base[index]!
                if value != .no {
                    let children = try descendants(index, domain)
                    for key in ["has", "hasNot"] {
                        if let branch = selector[key] as? [String: Any] {
                            let matches = try evaluate(branch, children, depth + 1)
                            let exists = matches.values.reduce(Truth.no, or)
                            value = and(value, key == "hasNot" ? negate(exists) : exists)
                        }
                    }
                    for key in ["hasText", "hasNotText"] where selector[key] != nil {
                        let subtree = [index] + children
                        let known = subtree.allSatisfy(readableText)
                        let joined = subtree.compactMap { nodes[$0].value["text"] as? String }.joined(separator: " ")
                        let matches = known ? try text(joined, selector[key]!, contains: true) : Truth.unknown
                        value = and(value, key == "hasNotText" ? negate(matches) : matches)
                    }
                }
                output[index] = value
            }
        case "":
            for index in domain {
                var value = Truth.yes
                let node = nodes[index].value, unavailable = Set(node["unavailableFields"] as? [String] ?? [])
                for (key, expected) in selector {
                    try tick()
                    let match: Truth
                    if unavailable.contains(key) || node[key] == nil || key == "text" && !readableText(index) { match = .unknown }
                    else if let expected = expected as? NSNumber, CFGetTypeID(expected) == CFBooleanGetTypeID() {
                        guard let actual = node[key] as? NSNumber, CFGetTypeID(actual) == CFBooleanGetTypeID() else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                        match = actual.boolValue == expected.boolValue ? .yes : .no
                    } else if let actual = node[key] as? String { match = try text(actual, expected) }
                    else { throw NativeActFailureError.code("TARGET_FACT_UNAVAILABLE") }
                    value = and(value, match)
                }
                output[index] = value
            }
        default: throw NativeActFailureError.code("INVALID_REQUEST")
        }
        return output
    }
}
