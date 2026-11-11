import { transform } from "esbuild";
import { parse } from "acorn";
import { hash } from "./runtime.js";
import type { SourceModule, SyntaxNode } from "./asset-closure.js";

export interface StaticAuthorTest {
  title: string;
  options: Record<string, unknown>;
  setup: boolean;
  cleanup: boolean;
  checks: number;
  modelDependent: boolean;
  dependencyProof: "sdk-only" | "unproven";
}
export interface StaticAuthorAnalysis {
  sourceHash: string;
  dependencyProof: "sdk-only" | "unproven";
  tests: StaticAuthorTest[];
}
const unavailable = Symbol("dynamic expression");
function value(
  node: SyntaxNode | undefined,
  constants: Map<string, unknown>,
): unknown | typeof unavailable {
  if (!node) return unavailable;
  if (node.type === "Literal" && !node.regex && typeof node.value !== "bigint")
    return node.value;
  if (node.type === "Identifier")
    return constants.has(node.name) ? constants.get(node.name) : unavailable;
  if (
    node.type === "UnaryExpression" &&
    node.operator === "-" &&
    node.argument.type === "Literal" &&
    typeof node.argument.value === "number"
  )
    return -node.argument.value;
  if (node.type === "ArrayExpression") {
    const elements = node.elements.map((item: SyntaxNode) =>
      value(item, constants),
    );
    return elements.includes(unavailable) ? unavailable : elements;
  }
  if (node.type === "ObjectExpression") {
    const object: Record<string, unknown> = {};
    for (const property of node.properties) {
      if (
        property.type !== "Property" ||
        (property.computed &&
          !(
            property.key.type === "Literal" &&
            typeof property.key.value === "string"
          )) ||
        property.kind !== "init" ||
        property.method
      )
        return unavailable;
      const key = property.computed
        ? property.key.value
        : (property.key.name ?? property.key.value);
      const item = value(property.value, constants);
      if (typeof key !== "string" || item === unavailable) return unavailable;
      Object.defineProperty(object, key, {
        value: item,
        enumerable: true,
        writable: true,
        configurable: true,
      });
    }
    return object;
  }
  return unavailable;
}
const operations = new Set([
  "backend",
  "wait",
  "check.ui",
  "check.network",
  "check.backend",
  "check.value",
  "check.visual",
]);
const methods: Record<string, Record<string, string>> = {
  context: {},
  app: {
    locator: "locator",
    getByRole: "locator",
    getByLabel: "locator",
    getByText: "locator",
    getByTestId: "locator",
    getByPlaceholder: "locator",
    launch: "value",
    terminate: "value",
    background: "value",
  },
  ui: {
    locator: "locator",
    getByRole: "locator",
    getByLabel: "locator",
    getByText: "locator",
    getByTestId: "locator",
    getByPlaceholder: "locator",
    tap: "value",
    type: "value",
    swipe: "value",
    key: "value",
    drag: "value",
    pinch: "value",
    observe: "value",
    read: "value",
    wait: "value",
    handleInterruption: "value",
    keyboardVisible: "value",
    resolve: "value",
  },
  locator: {
    locator: "locator",
    getByRole: "locator",
    getByLabel: "locator",
    getByText: "locator",
    getByTestId: "locator",
    getByPlaceholder: "locator",
    filter: "locator",
    and: "locator",
    or: "locator",
    nth: "locator",
    first: "locator",
    last: "locator",
    click: "value",
    tap: "value",
    longPress: "value",
    doubleTap: "value",
    type: "value",
    fill: "value",
    clear: "value",
    check: "value",
    uncheck: "value",
    dragTo: "value",
    pinch: "value",
    scroll: "value",
    scrollIntoViewIfNeeded: "value",
    collect: "value",
    textContent: "value",
    inputValue: "value",
    isEnabled: "value",
    isChecked: "value",
    isFocused: "value",
    count: "value",
    boundingBox: "value",
    screenshot: "value",
    waitFor: "value",
  },
  ai: { tap: "value", type: "value" },
  sdk: { connect: "value", call: "value" },
  net: {
    observe: "value",
    record: "recording",
    replay: "mock",
    decode: "value",
    request: "request",
    capture: "value",
    mock: "mock",
    uniqueId: "value",
    expectHit: "check",
    proxy: "value",
    flows: "value",
    fields: "value",
  },
  request: { wait: "value" },
  mock: { stop: "value" },
  recording: { stop: "recorded" },
  recorded: {},
  backend: { get: "value", post: "value", delete: "value" },
  testInfo: { attach: "value" },
  web: { page: "page", targets: "value" },
  page: {
    frame: "page",
    shadow: "page",
    locator: "locator",
    getByRole: "locator",
    getByText: "locator",
    getByLabel: "locator",
    getByTestId: "locator",
    mutate: "value",
    assertion: "check",
  },
  assertion: {
    toEqual: "check",
    toBeVisible: "check",
    toHaveText: "check",
    toBeChecked: "check",
    toHaveBeenCalled: "check",
    toHaveBeenCalledWith: "check",
  },
};

type DataShape =
  | "json"
  | "string"
  | "number"
  | "boolean"
  | "nullish"
  | "array"
  | "record";
interface DataValue {
  kind: "data";
  literal: unknown;
  shape: DataShape;
  region?: object;
  fields?: Map<string, DataValue>;
  elements?: DataValue[];
  element?: DataValue;
}
type ProofValue =
  | DataValue
  | { kind: "sdk"; name: string }
  | { kind: "import"; name: string }
  | { kind: "intrinsic"; name: string }
  | { kind: "function"; node: SyntaxNode; scope: Scope; pure?: boolean }
  | { kind: "unknown" };
interface Binding {
  mutable: boolean;
}
interface Scope {
  parent?: Scope;
  bindings: Map<string, Binding>;
}
interface Flow {
  values: Map<Binding, ProofValue>;
  heap: Map<object, DataValue>;
  effects: Set<"sdk" | "unknown">;
  mutations: Set<object>;
  proven: boolean;
  modelDependent: boolean;
  calls: number;
  checks: number;
  completion: "normal" | "return" | "throw";
  result?: ProofValue;
}
const unknown: ProofValue = { kind: "unknown" };
function data(...literal: [] | [unknown]): DataValue {
  const item = literal.length ? literal[0] : unavailable;
  if (Array.isArray(item)) {
    const elements = item.map((element) => data(element));
    return {
      kind: "data",
      literal: item,
      shape: "array",
      region: {},
      elements,
      element: elements.length ? elements.reduce(joinData) : data(),
    };
  }
  if (item !== null && typeof item === "object") {
    return {
      kind: "data",
      literal: item,
      shape: "record",
      region: {},
      fields: new Map(
        Object.entries(item).map(([key, value]) => [key, data(value)]),
      ),
    };
  }
  return {
    kind: "data",
    literal: item,
    shape:
      item === unavailable
        ? "json"
        : item == null
          ? "nullish"
          : (typeof item as "string" | "number" | "boolean"),
  };
}
const abstractData = (shape: DataShape): DataValue => ({
  kind: "data",
  literal: unavailable,
  shape,
});
function arrayData(element: DataValue = data()): DataValue {
  return { ...abstractData("array"), region: {}, element };
}
function current(item: DataValue, flow: Flow): DataValue {
  return item.region ? (flow.heap.get(item.region) ?? item) : item;
}
function joinData(left: DataValue, right: DataValue): DataValue {
  const sameRegion = left.region && left.region === right.region;
  return {
    kind: "data",
    literal: Object.is(left.literal, right.literal)
      ? left.literal
      : unavailable,
    shape: left.shape === right.shape ? left.shape : "json",
    ...(sameRegion ? { region: left.region } : {}),
    ...(left.shape === "array" && right.shape === "array"
      ? { element: joinData(left.element ?? data(), right.element ?? data()) }
      : {}),
    ...(left.fields && right.fields
      ? {
          fields: new Map(
            [...left.fields].map(([key, value]) => [
              key,
              joinData(value, right.fields!.get(key) ?? data(undefined)),
            ]),
          ),
        }
      : {}),
    ...(left.elements &&
    right.elements &&
    left.elements.length === right.elements.length
      ? {
          elements: left.elements.map((value, index) =>
            joinData(value, right.elements![index]),
          ),
        }
      : {}),
  };
}
function abstractAccumulator(
  item: DataValue,
  flow: Flow,
  depth = 0,
): DataValue {
  item = current(item, flow);
  if (depth > 8) return data();
  return {
    ...item,
    literal: unavailable,
    elements: undefined,
    ...(item.element
      ? { element: abstractAccumulator(item.element, flow, depth + 1) }
      : {}),
    ...(item.fields
      ? {
          fields: new Map(
            [...item.fields].map(([key, value]) => [
              key,
              abstractAccumulator(value, flow, depth + 1),
            ]),
          ),
        }
      : {}),
  };
}
function shapeKey(item: DataValue): string {
  return JSON.stringify([
    item.shape,
    item.element ? shapeKey(item.element) : null,
    item.fields
      ? [...item.fields].map(([key, value]) => [key, shapeKey(value)])
      : null,
  ]);
}
const sdk = (name: string): ProofValue => ({ kind: "sdk", name });
const copyFlow = (flow: Flow): Flow => ({
  ...flow,
  values: new Map(flow.values),
  heap: new Map(flow.heap),
  effects: new Set(flow.effects),
  mutations: new Set(flow.mutations),
});
function binding(scope: Scope, name: string): Binding | undefined {
  return (
    scope.bindings.get(name) ?? (scope.parent && binding(scope.parent, name))
  );
}
function declare(scope: Scope, name: string, mutable: boolean): Binding {
  const entry = { mutable };
  scope.bindings.set(name, entry);
  return entry;
}
function patternNames(node: SyntaxNode): string[] {
  if (node.type === "Identifier") return [node.name];
  if (node.type === "ObjectPattern")
    return node.properties.flatMap((property: SyntaxNode) =>
      patternNames(property.value ?? property.argument),
    );
  if (node.type === "ArrayPattern")
    return node.elements.flatMap((element: SyntaxNode) =>
      element ? patternNames(element) : [],
    );
  return [];
}
function predeclare(statements: SyntaxNode[], scope: Scope, flow: Flow): void {
  for (const raw of statements) {
    const statement =
      raw.type === "ExportNamedDeclaration" ? raw.declaration : raw;
    if (!statement) continue;
    if (statement.type === "VariableDeclaration")
      for (const declaration of statement.declarations)
        for (const name of patternNames(declaration.id))
          declare(scope, name, statement.kind === "let");
    else if (
      (statement.type === "FunctionDeclaration" ||
        statement.type === "ClassDeclaration") &&
      statement.id
    ) {
      const entry = declare(scope, statement.id.name, false);
      if (statement.type === "FunctionDeclaration")
        flow.values.set(entry, { kind: "function", node: statement, scope });
    }
  }
}
function reject(flow: Flow): ProofValue {
  flow.proven = false;
  flow.effects.add("unknown");
  return unknown;
}
function joinValue(left: ProofValue, right: ProofValue): ProofValue {
  if (left.kind === "data" && right.kind === "data")
    return joinData(left, right);
  if (
    left.kind === right.kind &&
    ["sdk", "import", "intrinsic"].includes(left.kind) &&
    "name" in left &&
    "name" in right &&
    left.name === right.name
  )
    return left;
  if (
    left.kind === "function" &&
    right.kind === "function" &&
    left.node === right.node &&
    left.scope === right.scope
  )
    return left;
  return unknown;
}
function regionValue(flow: Flow, region: object): DataValue | undefined {
  const visited = new Set<object>();
  const find = (item: ProofValue): DataValue | undefined => {
    if (item.kind !== "data") return;
    if (item.region === region) return item;
    if (item.region) {
      if (visited.has(item.region)) return;
      visited.add(item.region);
    }
    for (const child of [
      ...(item.fields?.values() ?? []),
      ...(item.elements ?? []),
      ...(item.element ? [item.element] : []),
    ]) {
      const found = find(child);
      if (found) return found;
    }
  };
  for (const item of flow.values.values()) {
    const found = find(item);
    if (found) return found;
  }
}
function widenArrays(flow: Flow): void {
  const visited = new Set<object>();
  const widen = (item: ProofValue) => {
    if (item.kind !== "data" || !item.region || visited.has(item.region))
      return;
    visited.add(item.region);
    const cell = current(item, flow);
    flow.heap.set(item.region, {
      ...cell,
      literal: unavailable,
      elements: undefined,
      ...(cell.element
        ? { element: { ...cell.element, literal: unavailable } }
        : {}),
    });
    for (const child of cell.fields?.values() ?? []) widen(child);
    for (const child of cell.elements ?? []) widen(child);
    if (cell.element) widen(cell.element);
  };
  for (const item of flow.values.values()) widen(item);
}
function mergeFlows(flows: Flow[]): Flow {
  const result = copyFlow(flows[0]);
  for (const flow of flows.slice(1)) {
    result.proven &&= flow.proven;
    result.modelDependent ||= flow.modelDependent;
    for (const effect of flow.effects) result.effects.add(effect);
    for (const region of flow.mutations) result.mutations.add(region);
    for (const [region, item] of flow.heap)
      result.heap.set(
        region,
        joinData(
          result.heap.get(region) ?? regionValue(result, region) ?? item,
          item,
        ),
      );
    // Setup and checks must be present on every reachable path, not merely one arm.
    result.calls = Math.min(result.calls, flow.calls);
    result.checks = Math.min(result.checks, flow.checks);
    result.result = joinValue(
      result.result ?? data(undefined),
      flow.result ?? data(undefined),
    );
    for (const [entry, item] of result.values)
      result.values.set(
        entry,
        joinValue(item, flow.values.get(entry) ?? unknown),
      );
  }
  return result;
}
function mergeCompletions(flows: Flow[]): Flow[] {
  return (["normal", "return", "throw"] as const).flatMap((completion) => {
    const matching = flows.filter((flow) => flow.completion === completion);
    return matching.length ? [mergeFlows(matching)] : [];
  });
}
function constants(scope: Scope, flow: Flow): Map<string, unknown> {
  const result = scope.parent
    ? constants(scope.parent, flow)
    : new Map<string, unknown>();
  for (const [name, entry] of scope.bindings) {
    const item = flow.values.get(entry);
    result.set(name, item?.kind === "data" ? item.literal : unavailable);
  }
  return result;
}
function staticProperty(node: SyntaxNode): string | undefined {
  return node.type === "MemberExpression" &&
    !node.computed &&
    node.property.type === "Identifier"
    ? node.property.name
    : undefined;
}
function literalTruth(item: ProofValue): boolean | undefined {
  return item.kind === "data" && item.literal !== unavailable
    ? Boolean(item.literal)
    : undefined;
}

// Only values originating in literals, JSON boundaries and proven computations
// are inert data. Callable provenance is never inferred from an author's name or TS type.
const intrinsicRoots = new Set([
  "JSON",
  "Array",
  "Object",
  "String",
  "Number",
  "Boolean",
]);
const inheritedNames = new Set(
  [
    Object.prototype,
    Array.prototype,
    String.prototype,
    Number.prototype,
    Boolean.prototype,
  ].flatMap((prototype) => Object.getOwnPropertyNames(prototype)),
);
const primitive = (item: ProofValue): item is DataValue =>
  item.kind === "data" &&
  ["string", "number", "boolean", "nullish"].includes(item.shape);
class CallbackProof {
  private readonly activeHelpers = new Set<SyntaxNode>();
  private budget = 20000;
  private expressionThrows: Flow[] = [];
  constructor(
    private readonly moduleScope: Scope,
    private readonly moduleFlow: Flow,
  ) {}
  private arguments(
    nodes: SyntaxNode[],
    scope: Scope,
    flow: Flow,
  ): ProofValue[] {
    return nodes.flatMap((node) => {
      if (node.type !== "SpreadElement")
        return [this.expression(node, scope, flow)];
      const item = this.expression(node.argument, scope, flow);
      if (item.kind !== "data") return [reject(flow)];
      const array = current(item, flow);
      return array.shape === "array" && array.elements
        ? array.elements
        : [reject(flow)];
    });
  }
  private member(
    owner: DataValue,
    name: string | undefined,
    flow: Flow,
    dynamicKey?: DataValue,
  ): ProofValue {
    owner = current(owner, flow);
    if (name !== undefined && owner.fields?.has(name))
      return owner.fields.get(name)!;
    // A primitive key can read an allocated data-only record without calling
    // author code. It can also miss or select an inherited native member, so
    // the result stays opaque: no literal, primitive or callable provenance.
    // Method/getter values and untracked owners cannot enter this boundary.
    if (
      name === undefined &&
      dynamicKey &&
      owner.shape === "record" &&
      owner.region &&
      owner.fields
    )
      return data();
    if (
      name === "length" &&
      (owner.shape === "array" || owner.shape === "string")
    )
      return owner.shape === "array" && owner.elements
        ? data(owner.elements.length)
        : typeof owner.literal === "string"
          ? data(owner.literal.length)
          : abstractData("number");
    if (name !== undefined && /^(0|[1-9][0-9]*)$/.test(name)) {
      if (owner.shape === "array")
        return owner.elements?.[Number(name)] ?? owner.element ?? data();
      if (owner.shape === "string") return abstractData("string");
    }
    // Unproven keys and literal prototype access remain rejected. Known
    // ordinary JSON fields are data or undefined, never callable provenance.
    if (
      name === undefined ||
      inheritedNames.has(name) ||
      name === "__proto__" ||
      name === "prototype"
    )
      return reject(flow);
    return data();
  }
  private property(
    node: SyntaxNode,
    scope: Scope,
    flow: Flow,
  ): { name?: string; dynamicKey?: DataValue } {
    if (!node.computed) return { name: staticProperty(node) };
    const key = this.expression(node.property, scope, flow);
    if (!primitive(key)) return {};
    return key.literal !== unavailable
      ? { name: String(key.literal) }
      : { dynamicKey: key };
  }
  private narrow(
    node: SyntaxNode,
    truth: boolean,
    scope: Scope,
    flow: Flow,
  ): void {
    if (node.type === "UnaryExpression" && node.operator === "!") {
      this.narrow(node.argument, !truth, scope, flow);
      return;
    }
    if (
      node.type === "LogicalExpression" &&
      ((node.operator === "&&" && truth) || (node.operator === "||" && !truth))
    ) {
      this.narrow(node.left, truth, scope, flow);
      this.narrow(node.right, truth, scope, flow);
      return;
    }
    let target: SyntaxNode | undefined, shape: DataShape | undefined;
    if (
      truth &&
      node.type === "CallExpression" &&
      node.callee.type === "MemberExpression" &&
      staticProperty(node.callee) === "isArray" &&
      node.callee.object.type === "Identifier" &&
      node.callee.object.name === "Array" &&
      !binding(scope, "Array")
    ) {
      target = node.arguments[0];
      shape = "array";
    }
    if (
      node.type === "BinaryExpression" &&
      ["===", "==", "!==", "!="].includes(node.operator)
    ) {
      const positive = truth === ["===", "=="].includes(node.operator);
      if (
        positive &&
        node.left.type === "UnaryExpression" &&
        node.left.operator === "typeof" &&
        node.right.type === "Literal" &&
        ["string", "number", "boolean"].includes(node.right.value)
      ) {
        target = node.left.argument;
        shape = node.right.value;
      }
    }
    if (!target || !shape) return;
    if (target.type === "Identifier") {
      const entry = binding(scope, target.name),
        item = entry && flow.values.get(entry);
      if (entry && item?.kind === "data")
        flow.values.set(entry, {
          ...current(item, flow),
          shape,
          literal: unavailable,
        });
    } else if (
      target.type === "MemberExpression" &&
      !target.computed &&
      target.object.type === "Identifier"
    ) {
      const entry = binding(scope, target.object.name),
        item = entry && flow.values.get(entry),
        name = staticProperty(target);
      if (entry && item?.kind === "data" && name) {
        const owner = current(item, flow),
          fields = new Map(owner.fields);
        fields.set(name, { ...data(), shape });
        const refined = { ...owner, fields };
        flow.values.set(entry, refined);
        if (owner.region) flow.heap.set(owner.region, refined);
      }
    }
  }
  expression(
    node: SyntaxNode | undefined,
    scope: Scope,
    flow: Flow,
    awaited = false,
  ): ProofValue {
    if (--this.budget < 0) return reject(flow);
    if (flow.completion !== "normal") return data();
    if (!node) return reject(flow);
    if (node.type === "Identifier") {
      const entry = binding(scope, node.name);
      if (!entry && node.name === "undefined") return data(undefined);
      if (!entry && node.name === "NaN") return data(NaN);
      if (!entry && node.name === "Infinity") return data(Infinity);
      return entry
        ? (flow.values.get(entry) ?? reject(flow))
        : intrinsicRoots.has(node.name)
          ? { kind: "intrinsic", name: node.name }
          : reject(flow);
    }
    if (node.type === "Literal")
      return !node.regex && typeof node.value !== "bigint"
        ? data(node.value)
        : reject(flow);
    if (node.type === "AwaitExpression")
      return this.expression(node.argument, scope, flow, true);
    if (["ArrowFunctionExpression", "FunctionExpression"].includes(node.type))
      return { kind: "function", node, scope };
    if (node.type === "ObjectExpression" || node.type === "ArrayExpression") {
      const fields = new Map<string, DataValue>(),
        elements: DataValue[] = [];
      let spreadElement: DataValue | undefined;
      for (const child of node.type === "ArrayExpression"
        ? node.elements
        : node.properties) {
        if (!child) {
          elements.push(data(undefined));
          continue;
        }
        if (child.type === "SpreadElement") {
          const spread = this.expression(child.argument, scope, flow);
          if (spread.kind !== "data") return reject(flow);
          const source = current(spread, flow);
          if (node.type === "ArrayExpression") {
            if (source.shape !== "array") return reject(flow);
            if (!source.elements)
              spreadElement = spreadElement
                ? joinData(spreadElement, source.element ?? data())
                : (source.element ?? data());
            else elements.push(...source.elements);
          } else {
            if (!source.fields) return reject(flow);
            for (const [key, item] of source.fields) fields.set(key, item);
          }
          continue;
        }
        if (node.type === "ArrayExpression") {
          const item = this.expression(child, scope, flow);
          if (item.kind !== "data") return reject(flow);
          elements.push(item);
        } else {
          if (
            child.type !== "Property" ||
            child.kind !== "init" ||
            child.method
          )
            return reject(flow);
          const key = child.computed
            ? this.expression(child.key, scope, flow)
            : data(child.key.name ?? child.key.value);
          const item = this.expression(child.value, scope, flow);
          if (
            !primitive(key) ||
            key.literal === unavailable ||
            key.literal === "__proto__" ||
            item.kind !== "data"
          )
            return reject(flow);
          fields.set(String(key.literal), item);
        }
      }
      const literal = value(node, constants(scope, flow));
      const allElements = [
        ...elements,
        ...(spreadElement ? [spreadElement] : []),
      ];
      return node.type === "ArrayExpression"
        ? {
            kind: "data",
            shape: "array",
            region: {},
            literal: spreadElement ? unavailable : literal,
            ...(spreadElement ? {} : { elements }),
            element: allElements.length ? allElements.reduce(joinData) : data(),
          }
        : { kind: "data", shape: "record", region: {}, literal, fields };
    }
    if (node.type === "MemberExpression" && !node.optional) {
      const owner = this.expression(node.object, scope, flow),
        property = this.property(node, scope, flow),
        name = property.name;
      if (owner.kind === "data")
        return this.member(owner, name, flow, property.dynamicKey);
      if (
        owner.kind === "intrinsic" &&
        name &&
        [
          "JSON.parse",
          "JSON.stringify",
          "Array.isArray",
          "Object.keys",
          "Object.values",
          "Object.entries",
          "Object.hasOwn",
        ].includes(owner.name + "." + name)
      )
        return { kind: "intrinsic", name: owner.name + "." + name };
      if (owner.kind === "sdk" && owner.name === "context" && name === "agent")
        flow.modelDependent = true;
      if (owner.kind !== "sdk" || node.computed) return reject(flow);
      if (
        owner.name === "context" &&
        name &&
        ["app", "ui", "net", "backend", "testInfo", "web"].includes(name)
      )
        return sdk(name);
      if (owner.name === "context" && name === "deviceId")
        return abstractData("string");
      if (owner.name === "app" && (name === "ai" || name === "sdk"))
        return sdk(name);
      if (owner.name === "recording" && name === "recordingId")
        return abstractData("string");
      if (owner.name === "recording" && name === "afterSeq")
        return abstractData("number");
      if (owner.name === "assertion" && name === "not") return owner;
      return reject(flow);
    }
    if (node.type === "AssignmentExpression") {
      const right = this.expression(node.right, scope, flow),
        entry =
          node.left.type === "Identifier"
            ? binding(scope, node.left.name)
            : undefined,
        previous = entry && flow.values.get(entry);
      if (
        !entry?.mutable ||
        previous?.kind !== "data" ||
        right.kind !== "data" ||
        ![
          "=",
          "+=",
          "-=",
          "*=",
          "/=",
          "%=",
          "**=",
          "<<=",
          ">>=",
          ">>>=",
          "|=",
          "^=",
          "&=",
        ].includes(node.operator) ||
        (node.operator !== "=" && (!primitive(previous) || !primitive(right)))
      )
        return reject(flow);
      const assigned =
        node.operator === "="
          ? right
          : abstractData(
              node.operator === "+=" && previous.shape === "string"
                ? "string"
                : "number",
            );
      flow.values.set(entry, assigned);
      flow.mutations.add(entry);
      return assigned;
    }
    if (node.type === "UpdateExpression") {
      const entry =
          node.argument.type === "Identifier"
            ? binding(scope, node.argument.name)
            : undefined,
        item = entry && flow.values.get(entry);
      if (!entry?.mutable || !item || !primitive(item)) return reject(flow);
      flow.values.set(entry, abstractData("number"));
      flow.mutations.add(entry);
      return abstractData("number");
    }
    if (node.type === "UnaryExpression") {
      const argument = this.expression(node.argument, scope, flow);
      if (
        argument.kind !== "data" ||
        !["!", "+", "-", "~", "typeof", "void"].includes(node.operator) ||
        (["+", "-", "~"].includes(node.operator) && !primitive(argument))
      )
        return reject(flow);
      if (node.operator === "!" && argument.literal !== unavailable)
        return data(!argument.literal);
      if (node.operator === "void") return data(undefined);
      return node.operator === "typeof"
        ? abstractData("string")
        : node.operator === "!"
          ? abstractData("boolean")
          : abstractData("number");
    }
    if (node.type === "BinaryExpression") {
      const left = this.expression(node.left, scope, flow),
        right = this.expression(node.right, scope, flow);
      if (
        left.kind !== "data" ||
        right.kind !== "data" ||
        ![
          "==",
          "!=",
          "===",
          "!==",
          "<",
          "<=",
          ">",
          ">=",
          "+",
          "-",
          "*",
          "/",
          "%",
          "**",
          "<<",
          ">>",
          ">>>",
          "|",
          "^",
          "&",
          "in",
        ].includes(node.operator)
      )
        return reject(flow);
      if (
        !["===", "!==", "in"].includes(node.operator) &&
        (!primitive(left) || !primitive(right))
      )
        return reject(flow);
      if (
        left.literal !== unavailable &&
        right.literal !== unavailable &&
        ["===", "!=="].includes(node.operator)
      )
        return data(
          node.operator === "==="
            ? left.literal === right.literal
            : left.literal !== right.literal,
        );
      return abstractData(
        ["==", "!=", "===", "!==", "<", "<=", ">", ">=", "in"].includes(
          node.operator,
        )
          ? "boolean"
          : node.operator === "+" &&
              (left.shape === "string" || right.shape === "string")
            ? "string"
            : "number",
      );
    }
    if (node.type === "LogicalExpression") {
      const left = this.expression(node.left, scope, flow);
      if (left.kind !== "data") return reject(flow);
      const truth = literalTruth(left),
        evaluateRight =
          node.operator === "??"
            ? left.literal === unavailable
              ? undefined
              : left.literal === null || left.literal === undefined
            : truth === undefined
              ? undefined
              : node.operator === "&&"
                ? truth
                : !truth;
      if (evaluateRight === false) return left;
      if (evaluateRight === true) {
        this.narrow(node.left, node.operator !== "||", scope, flow);
        return this.expression(node.right, scope, flow);
      }
      const rightFlow = copyFlow(flow);
      this.narrow(node.left, node.operator !== "||", scope, rightFlow);
      const right = this.expression(node.right, scope, rightFlow);
      return this.expressionBranches(
        [
          { flow: copyFlow(flow), value: left },
          { flow: rightFlow, value: right },
        ],
        flow,
      );
    }
    if (node.type === "ConditionalExpression") {
      const condition = this.expression(node.test, scope, flow);
      if (condition.kind !== "data") return reject(flow);
      const truth = literalTruth(condition);
      const branches = (truth === undefined ? [true, false] : [truth]).map(
        (positive) => {
          const next = copyFlow(flow);
          this.narrow(node.test, positive, scope, next);
          return {
            flow: next,
            value: this.expression(
              positive ? node.consequent : node.alternate,
              scope,
              next,
            ),
          };
        },
      );
      return this.expressionBranches(branches, flow);
    }
    if (node.type === "TemplateLiteral") {
      const args = this.arguments(node.expressions, scope, flow);
      return args.every(primitive) ? abstractData("string") : reject(flow);
    }
    if (node.type === "SequenceExpression")
      return (
        this.arguments(node.expressions, scope, flow).at(-1) ?? reject(flow)
      );
    if (node.type === "NewExpression") {
      const args = this.arguments(node.arguments, scope, flow);
      if (
        node.callee.type === "Identifier" &&
        node.callee.name === "Error" &&
        !binding(scope, "Error")
      )
        return args.every(primitive) ? data() : reject(flow);
      this.expression(node.callee, scope, flow);
      return reject(flow);
    }
    if (node.type !== "CallExpression" || node.optional) return reject(flow);
    const callee = node.callee;
    const imported =
      callee.type === "Identifier"
        ? this.expression(callee, scope, flow)
        : undefined;
    if (imported?.kind === "function")
      return this.invoke(
        imported,
        this.arguments(node.arguments, scope, flow),
        flow,
        awaited,
        !!imported.pure,
      );
    if (imported?.kind === "intrinsic")
      return this.intrinsic(
        imported.name,
        this.arguments(node.arguments, scope, flow),
        flow,
      );
    if (imported?.kind === "import" && imported.name === "expect") {
      const args = this.arguments(node.arguments, scope, flow),
        actual = args[0];
      return args.length >= 1 &&
        args.length <= 2 &&
        (actual.kind === "data" ||
          (actual.kind === "sdk" &&
            ["locator", "request"].includes(actual.name))) &&
        args.slice(1).every((item) => item.kind === "data")
        ? sdk("assertion")
        : reject(flow);
    }
    if (imported?.kind === "import" && imported.name === "op") {
      const args = this.arguments(node.arguments, scope, flow),
        operation = args[0];
      if (
        operation?.kind === "data" &&
        typeof operation.literal === "string" &&
        operation.literal.startsWith("agent.")
      )
        flow.modelDependent = true;
      if (
        !awaited ||
        args.length !== 2 ||
        operation?.kind !== "data" ||
        typeof operation.literal !== "string" ||
        !operations.has(operation.literal) ||
        args[1].kind !== "data"
      )
        return reject(flow);
      flow.effects.add("sdk");
      if (operation.literal.startsWith("check.")) flow.checks++;
      flow.calls++;
      return data();
    }
    const owner =
      callee.type === "MemberExpression"
        ? this.expression(callee.object, scope, flow)
        : undefined;
    if (callee.type !== "Identifier" && callee.type !== "MemberExpression")
      this.expression(callee, scope, flow);
    const method =
        callee.type === "MemberExpression"
          ? this.property(callee, scope, flow).name
          : undefined,
      args = this.arguments(node.arguments, scope, flow);
    if (owner?.kind === "intrinsic" && method)
      return this.intrinsic(owner.name + "." + method, args, flow);
    if (owner?.kind === "data" && method)
      return this.dataCall(current(owner, flow), method, args, flow);
    if (
      owner?.kind === "import" &&
      owner.name === "expect" &&
      method === "uiState"
    ) {
      const id = args[0]?.kind === "data" ? args[0].literal : unavailable,
        query = args[1]?.kind === "data" ? args[1].literal : unavailable;
      return args.length === 2 &&
        typeof id === "string" &&
        query &&
        typeof query === "object" &&
        !Array.isArray(query) &&
        Object.keys(query).length === 1 &&
        (query as Record<string, unknown>).property === "keyboardVisible"
        ? sdk("uiStateAssertion")
        : reject(flow);
    }
    if (
      owner?.kind === "sdk" &&
      owner.name === "uiStateAssertion" &&
      method === "toEqual"
    ) {
      const expected = args[0]?.kind === "data" ? args[0].literal : unavailable,
        options = args[1]?.kind === "data" ? args[1].literal : unavailable;
      if (
        !awaited ||
        args.length < 1 ||
        args.length > 2 ||
        typeof expected !== "boolean" ||
        (args.length === 2 &&
          (!options ||
            typeof options !== "object" ||
            Array.isArray(options) ||
            Object.keys(options).length !== 1 ||
            typeof (options as Record<string, unknown>).timeoutMs !== "number"))
      )
        return reject(flow);
      flow.effects.add("sdk");
      flow.checks++;
      flow.calls++;
      return data();
    }
    if (
      owner?.kind !== "sdk" ||
      !method ||
      !Object.hasOwn(methods, owner.name) ||
      !Object.hasOwn(methods[owner.name], method)
    )
      return reject(flow);
    const locatorArgument =
      owner.name === "locator" && ["and", "or", "dragTo"].includes(method);
    if (
      args.some(
        (item, index) =>
          item.kind !== "data" &&
          !(
            locatorArgument &&
            index === 0 &&
            item.kind === "sdk" &&
            item.name === "locator"
          ),
      )
    )
      return reject(flow);
    const result = methods[owner.name][method];
    const synchronous =
      ["locator", "assertion", "request", "page"].includes(result) ||
      (owner.name === "net" && method === "uniqueId");
    if (!synchronous && !awaited) return reject(flow);
    flow.effects.add("sdk");
    if (result === "check") flow.checks++;
    if (!synchronous) flow.calls++;
    if (!["value", "check", "recorded"].includes(result)) return sdk(result);
    // These facets actually return JSON over attempt.op (or a primitive/void).
    // Opaque SDK bridges and Web mutations are not granted inert return values.
    if (owner.name === "sdk" || (owner.name === "page" && method === "mutate"))
      return unknown;
    if (owner.name === "testInfo") return data(undefined);
    if (
      (owner.name === "locator" &&
        ["textContent", "inputValue"].includes(method)) ||
      (owner.name === "net" && method === "uniqueId")
    )
      return abstractData("string");
    if (owner.name === "locator" && method === "count")
      return abstractData("number");
    if (
      (owner.name === "locator" &&
        ["isEnabled", "isChecked", "isFocused"].includes(method)) ||
      (owner.name === "ui" && method === "keyboardVisible")
    )
      return abstractData("boolean");
    return data();
  }
  private intrinsic(name: string, args: ProofValue[], flow: Flow): ProofValue {
    if (["String", "Number", "Boolean"].includes(name))
      return args.length <= 1 && args.every(primitive)
        ? abstractData(name.toLowerCase() as DataShape)
        : reject(flow);
    if (name === "JSON.parse")
      return args.length === 1 &&
        args[0].kind === "data" &&
        args[0].shape === "string"
        ? data()
        : reject(flow);
    if (name === "JSON.stringify")
      return args.length === 1 && args[0].kind === "data"
        ? abstractData("string")
        : reject(flow);
    if (name === "Array.isArray")
      return args.length === 1 && args[0].kind === "data"
        ? abstractData("boolean")
        : reject(flow);
    if (
      ["Object.keys", "Object.values", "Object.entries"].includes(name) &&
      args.length === 1 &&
      args[0].kind === "data"
    )
      return arrayData(
        name === "Object.keys"
          ? abstractData("string")
          : name === "Object.entries"
            ? arrayData()
            : data(),
      );
    if (name === "Object.hasOwn")
      return args.length === 2 && args[0].kind === "data" && primitive(args[1])
        ? abstractData("boolean")
        : reject(flow);
    return reject(flow);
  }
  private dataCall(
    owner: DataValue,
    method: string,
    args: ProofValue[],
    flow: Flow,
  ): ProofValue {
    if (owner.fields?.has(method)) return reject(flow);
    if (owner.shape === "string") {
      if (!args.every(primitive)) return reject(flow);
      if (
        ["trim", "trimStart", "trimEnd", "toLowerCase", "toUpperCase"].includes(
          method,
        ) &&
        !args.length
      )
        return abstractData("string");
      if (
        [
          "slice",
          "substring",
          "charAt",
          "at",
          "repeat",
          "padStart",
          "padEnd",
          "concat",
        ].includes(method)
      )
        return abstractData("string");
      if (["includes", "startsWith", "endsWith"].includes(method))
        return abstractData("boolean");
      if (
        ["indexOf", "lastIndexOf", "charCodeAt", "codePointAt"].includes(method)
      )
        return abstractData("number");
      if (method === "split") return arrayData(abstractData("string"));
    }
    if (owner.shape !== "array") return reject(flow);
    const element = owner.element ?? data();
    if (["map", "filter", "some", "every", "reduce"].includes(method)) {
      const callback = args[0];
      if (
        callback?.kind !== "function" ||
        callback.node.async ||
        args.length !== (method === "reduce" ? 2 : 1) ||
        (method === "reduce" && args[1].kind !== "data")
      )
        return reject(flow);
      if (method === "reduce") {
        // The next invocation receives the previous result, not the initial
        // literal. Reach a shape fixed point before excluding any callback arm.
        let accumulator = abstractAccumulator(args[1] as DataValue, flow);
        for (let iteration = 0; iteration < 8; iteration++) {
          const result = this.invoke(
            callback,
            [accumulator, element, abstractData("number"), owner],
            flow,
            false,
            true,
          );
          if (result.kind !== "data") return reject(flow);
          const joined = abstractAccumulator(
            joinData(accumulator, result),
            flow,
          );
          if (shapeKey(joined) === shapeKey(accumulator))
            return joinData(args[1] as DataValue, joined);
          accumulator = joined;
        }
        return reject(flow);
      }
      const result = this.invoke(
        callback,
        [element, abstractData("number"), owner],
        flow,
        false,
        true,
      );
      if (result.kind !== "data") return reject(flow);
      if (method === "map") return arrayData(result);
      if (method === "filter") return arrayData(element);
      return abstractData("boolean");
    }
    if (
      method === "push" &&
      owner.region &&
      args.every((item) => item.kind === "data")
    ) {
      const appended = args as DataValue[],
        next = {
          ...owner,
          literal: unavailable,
          elements: undefined,
          element: [element, ...appended].reduce(joinData),
        };
      flow.heap.set(owner.region, next);
      flow.mutations.add(owner.region);
      return abstractData("number");
    }
    if (!args.every((item) => item.kind === "data")) return reject(flow);
    if (method === "slice") return arrayData(element);
    if (method === "concat")
      return arrayData(
        args.reduce<DataValue>(
          (item, arg) =>
            arg.kind === "data"
              ? joinData(
                  item,
                  arg.shape === "array" ? (arg.element ?? data()) : arg,
                )
              : item,
          element,
        ),
      );
    if (method === "includes") return abstractData("boolean");
    if (["indexOf", "lastIndexOf"].includes(method))
      return abstractData("number");
    // join invokes coercion; it is only pure for proven primitive elements.
    if (method === "join" && primitive(element) && args.every(primitive))
      return abstractData("string");
    return reject(flow);
  }
  declarations(
    node: SyntaxNode,
    scope: Scope,
    flow: Flow,
    module = false,
  ): void {
    if (!["const", "let"].includes(node.kind)) {
      reject(flow);
      return;
    }
    for (const declaration of node.declarations) {
      const item = declaration.init
        ? this.expression(declaration.init, scope, flow)
        : data(undefined);
      if (
        item.kind !== "data" &&
        (node.kind !== "const" ||
          !["sdk", "function", "intrinsic"].includes(item.kind) ||
          (module && item.kind === "sdk"))
      ) {
        reject(flow);
        continue;
      }
      this.assignPattern(declaration.id, item, scope, flow, module);
    }
  }
  private assignPattern(
    node: SyntaxNode,
    item: ProofValue,
    scope: Scope,
    flow: Flow,
    module = false,
  ): void {
    if (node.type === "Identifier") {
      const entry = scope.bindings.get(node.name);
      if (!entry) {
        reject(flow);
        return;
      }
      flow.values.set(
        entry,
        module && entry.mutable && item.kind === "data"
          ? { ...item, literal: unavailable }
          : item,
      );
      return;
    }
    if (item.kind !== "data") {
      reject(flow);
      return;
    }
    if (node.type === "ObjectPattern") {
      for (const property of node.properties) {
        if (property.type !== "Property" || property.computed) {
          reject(flow);
          continue;
        }
        this.assignPattern(
          property.value,
          this.member(
            item,
            String(property.key.name ?? property.key.value),
            flow,
          ),
          scope,
          flow,
          module,
        );
      }
      return;
    }
    if (node.type === "ArrayPattern") {
      node.elements.forEach((element: SyntaxNode, index: number) => {
        if (element)
          this.assignPattern(
            element,
            this.member(item, String(index), flow),
            scope,
            flow,
            module,
          );
      });
      return;
    }
    reject(flow);
  }
  private expressionBranches(
    branches: Array<{ flow: Flow; value: ProofValue }>,
    flow: Flow,
  ): ProofValue {
    const successful = branches.filter(
        (branch) => branch.flow.completion === "normal",
      ),
      thrown = branches
        .filter((branch) => branch.flow.completion === "throw")
        .map((branch) => branch.flow);
    if (!successful.length) {
      Object.assign(flow, mergeFlows(thrown));
      return data();
    }
    this.expressionThrows.push(...thrown);
    Object.assign(flow, mergeFlows(successful.map((branch) => branch.flow)));
    return successful.map((branch) => branch.value).reduce(joinValue);
  }

  private invoke(
    helper: Extract<ProofValue, { kind: "function" }>,
    args: ProofValue[],
    flow: Flow,
    awaited: boolean,
    pure: boolean,
  ): ProofValue {
    const node = helper.node;
    if (
      node.generator ||
      (node.async && !awaited) ||
      node.params.some(
        (parameter: SyntaxNode) => parameter.type !== "Identifier",
      ) ||
      args.some((item) => item.kind !== "data" && item.kind !== "sdk") ||
      this.activeHelpers.has(node)
    )
      return reject(flow);
    const baseline = new Set<object>([
      ...flow.values.keys(),
      ...flow.heap.keys(),
    ]);
    const visited = new Set<object>();
    const visit = (item: ProofValue) => {
      if (item.kind !== "data") return;
      if (item.region) {
        if (visited.has(item.region)) return;
        visited.add(item.region);
        baseline.add(item.region);
      }
      for (const child of item.fields?.values() ?? []) visit(child);
      for (const child of item.elements ?? []) visit(child);
      if (item.element) visit(item.element);
    };
    for (const item of flow.values.values()) visit(item);
    for (const item of args) visit(item);
    const scope: Scope = { parent: helper.scope, bindings: new Map() },
      child = copyFlow(flow);
    child.effects = new Set();
    child.mutations = new Set();
    child.calls = 0;
    child.checks = 0;
    for (const [index, parameter] of node.params.entries())
      child.values.set(
        declare(scope, parameter.name, true),
        args[index] ?? data(undefined),
      );
    this.activeHelpers.add(node);
    let exits: Flow[];
    if (node.body.type === "BlockStatement") {
      predeclare(node.body.body, scope, child);
      exits = this.statements(node.body.body, scope, [child]);
    } else {
      child.result = this.expression(node.body, scope, child);
      child.completion = "return";
      exits = [child];
    }
    this.activeHelpers.delete(node);
    const successful = exits.filter((exit) => exit.completion !== "throw"),
      thrown = exits.filter((exit) => exit.completion === "throw");
    const all = mergeFlows(exits);
    if (
      pure &&
      (all.effects.size ||
        [...all.mutations].some((region) => baseline.has(region)))
    )
      reject(all);
    const apply = (result: Flow): Flow => ({
      ...result,
      proven: flow.proven && all.proven,
      modelDependent: flow.modelDependent || all.modelDependent,
      calls: flow.calls + result.calls,
      checks: flow.checks + result.checks,
      effects: new Set([...flow.effects, ...all.effects]),
      mutations: new Set([...flow.mutations, ...all.mutations]),
    });
    if (!successful.length) {
      Object.assign(flow, apply(all));
      return data();
    }
    this.expressionThrows.push(...thrown.map(apply));
    const result = successful
      .map((exit) =>
        exit.completion === "return"
          ? (exit.result ?? data(undefined))
          : data(undefined),
      )
      .reduce(joinValue);
    Object.assign(flow, apply(mergeFlows(successful)), {
      completion: "normal",
      result: undefined,
    });
    return pure && result.kind !== "data" ? reject(flow) : result;
  }

  private statement(node: SyntaxNode, scope: Scope, flow: Flow): Flow[] {
    if (--this.budget < 0) {
      reject(flow);
      return [flow];
    }
    const outerThrows = this.expressionThrows;
    this.expressionThrows = [];
    const exits = this.statementBody(node, scope, flow);
    const thrown = this.expressionThrows;
    this.expressionThrows = outerThrows;
    return mergeCompletions([...exits, ...thrown]);
  }

  private statementBody(node: SyntaxNode, scope: Scope, flow: Flow): Flow[] {
    if (node.type === "BlockStatement") {
      const block = { parent: scope, bindings: new Map<string, Binding>() };
      predeclare(node.body, block, flow);
      return this.statements(node.body, block, [flow]);
    }
    if (node.type === "FunctionDeclaration") return [flow];
    if (node.type === "VariableDeclaration")
      this.declarations(node, scope, flow);
    else if (node.type === "ExpressionStatement")
      this.expression(node.expression, scope, flow);
    else if (node.type === "IfStatement") {
      const condition = this.expression(node.test, scope, flow);
      if (flow.completion !== "normal") return [flow];
      if (condition.kind !== "data") reject(flow);
      const truth = literalTruth(condition),
        branches: Flow[] = [];
      if (truth !== false) {
        const positive = copyFlow(flow);
        this.narrow(node.test, true, scope, positive);
        branches.push(...this.statement(node.consequent, scope, positive));
      }
      if (truth !== true) {
        const negative = copyFlow(flow);
        this.narrow(node.test, false, scope, negative);
        branches.push(
          ...(node.alternate
            ? this.statement(node.alternate, scope, negative)
            : [negative]),
        );
      }
      return mergeCompletions(branches);
    } else if (node.type === "ForOfStatement") {
      const iterable = this.expression(node.right, scope, flow);
      if (flow.completion !== "normal") return [flow];
      const declaration =
        node.left.type === "VariableDeclaration" &&
        node.left.kind === "const" &&
        node.left.declarations.length === 1
          ? node.left.declarations[0]
          : undefined;
      if (
        node.await ||
        !declaration ||
        declaration.id.type !== "Identifier" ||
        declaration.init ||
        iterable.kind !== "data"
      ) {
        reject(flow);
        return [flow];
      }
      const array = current(iterable, flow);
      if (array.shape !== "array") {
        reject(flow);
        return [flow];
      }
      if (!array.elements) {
        // A runtime data array is finite but may be empty. Widen mutable data
        // before the symbolic iteration so later iterations cannot hide effects.
        const iterationFlow = copyFlow(flow);
        widenArrays(iterationFlow);
        for (const [entry, item] of iterationFlow.values)
          if (entry.mutable && item.kind === "data")
            iterationFlow.values.set(entry, { ...item, literal: unavailable });
        const iteration = {
          parent: scope,
          bindings: new Map<string, Binding>(),
        };
        iterationFlow.values.set(
          declare(iteration, declaration.id.name, false),
          array.element ?? data(),
        );
        const body = this.statement(node.body, iteration, iterationFlow);
        if (
          array.region &&
          body.some((exit) => exit.mutations.has(array.region!))
        )
          for (const exit of body) reject(exit);
        return mergeCompletions([copyFlow(flow), ...body]);
      }
      let exits = [flow];
      for (const element of array.elements) {
        exits = mergeCompletions(
          exits.flatMap((current) => {
            if (current.completion !== "normal") return [current];
            const iteration = {
              parent: scope,
              bindings: new Map<string, Binding>(),
            };
            current.values.set(
              declare(iteration, declaration.id.name, false),
              element,
            );
            return this.statement(node.body, iteration, current);
          }),
        );
        if (
          array.region &&
          exits.some((exit) => exit.mutations.has(array.region!))
        )
          for (const exit of exits) reject(exit);
      }
      return exits;
    } else if (
      node.type === "ReturnStatement" ||
      node.type === "ThrowStatement"
    ) {
      const result = node.argument
        ? this.expression(node.argument, scope, flow)
        : data(undefined);
      if (flow.completion !== "normal") return [flow];
      if (
        result.kind !== "data" &&
        !(node.type === "ReturnStatement" && result.kind === "sdk")
      )
        reject(flow);
      flow.result = result;
      flow.completion = node.type === "ReturnStatement" ? "return" : "throw";
    } else if (node.type !== "EmptyStatement") reject(flow);
    return [flow];
  }

  private statements(nodes: SyntaxNode[], scope: Scope, flows: Flow[]): Flow[] {
    for (const node of nodes)
      flows = mergeCompletions(
        flows.flatMap((flow) =>
          flow.completion === "normal"
            ? this.statement(node, scope, flow)
            : [flow],
        ),
      );
    return flows;
  }

  analyze(callback: SyntaxNode): {
    proven: boolean;
    modelDependent: boolean;
    checks: number;
    calls: number;
  } {
    if (
      !callback ||
      !["ArrowFunctionExpression", "FunctionExpression"].includes(
        callback.type,
      ) ||
      callback.generator ||
      callback.params.length !== 1 ||
      callback.params[0].type !== "Identifier" ||
      callback.body.type !== "BlockStatement"
    )
      return { proven: false, modelDependent: false, checks: 0, calls: 0 };
    this.budget = 20000;
    const scope = {
        parent: this.moduleScope,
        bindings: new Map<string, Binding>(),
      },
      flow = copyFlow(this.moduleFlow);
    // Module-owned arrays can have been mutated by an earlier hook. Their
    // initial elements cannot prove a later branch or mandatory loop executes.
    widenArrays(flow);
    flow.calls = 0;
    flow.checks = 0;
    flow.completion = "normal";
    flow.effects = new Set();
    flow.mutations = new Set();
    if (callback.id)
      flow.values.set(declare(scope, callback.id.name, false), unknown);
    const context = declare(scope, callback.params[0].name, false);
    flow.values.set(context, sdk("context"));
    predeclare(callback.body.body, scope, flow);
    const exits = this.statements(callback.body.body, scope, [flow]);
    const successful = exits.filter((exit) => exit.completion !== "throw");
    const result = mergeFlows(exits);
    // Provenance and model dependence include throwing arms. Only a successful
    // callback can establish mandatory setup/cleanup calls or checks.
    result.calls = successful.length
      ? Math.min(...successful.map((exit) => exit.calls))
      : 0;
    result.checks = successful.length
      ? Math.min(...successful.map((exit) => exit.checks))
      : 0;
    result.proven &&= successful.every(
      (exit) => exit.completion !== "return" || exit.result?.kind === "data",
    );
    return result;
  }
}

export async function analyzeTypeScript(
  source: string,
): Promise<StaticAuthorAnalysis> {
  const javascript = await transform(source, {
    loader: "ts",
    target: "esnext",
  });
  return analyzeJavaScript(javascript.code, source);
}
export function analyzeJavaScript(
  javascript: string,
  source: string,
): StaticAuthorAnalysis {
  const tree = parse(javascript, {
    ecmaVersion: "latest",
    sourceType: "module",
  }) as unknown as SyntaxNode;
  return analyzeAuthorModules(
    new Map([
      [
        "entry",
        {
          tree,
          imports: new Map([["@vilox/test", "@vilox/test"]]),
          scope: { bindings: new Map() },
        },
      ],
    ]),
    new Map([["entry", source]]),
  ).get("entry")!;
}

// Resolution and bytes belong to the collector. Proof never resolves packages,
// imports an author module, or trusts an export because its module was captured.
export function analyzeAuthorModules(
  modules: ReadonlyMap<string, SourceModule>,
  sources: ReadonlyMap<string, string>,
  jsonModules: ReadonlyMap<string, unknown> = new Map(),
): Map<string, StaticAuthorAnalysis> {
  interface ModuleProof {
    scope: Scope;
    flow: Flow;
    exports: Map<string, ProofValue>;
    analysis: StaticAuthorAnalysis;
  }
  const completed = new Map<string, ModuleProof>(),
    active = new Set<string>();
  const emptyFlow = (): Flow => ({
    values: new Map(),
    heap: new Map(),
    effects: new Set(),
    mutations: new Set(),
    proven: true,
    modelDependent: false,
    calls: 0,
    checks: 0,
    completion: "normal",
  });
  const visit = (path: string): ModuleProof | undefined => {
    if (completed.has(path)) return completed.get(path);
    if (active.has(path)) return;
    const module = modules.get(path);
    if (!module) return;
    active.add(path);
    const scope: Scope = { bindings: new Map() },
      flow = emptyFlow(),
      exports = new Map<string, ProofValue>();
    const proof = new CallbackProof(scope, flow),
      tests: Array<{
        title: string;
        options: Record<string, unknown>;
        callback: SyntaxNode;
      }> = [],
      before: SyntaxNode[] = [],
      after: SyntaxNode[] = [];
    predeclare(module.tree.body, scope, flow);
    const importValue = (specifier: string, name: string): ProofValue => {
      const dependency = module.imports.get(specifier);
      if (!dependency) {
        reject(flow);
        return unknown;
      }
      if (jsonModules.has(dependency)) {
        if (name !== "default") {
          reject(flow);
          return unknown;
        }
        return data(jsonModules.get(dependency));
      }
      const resolved = visit(dependency);
      if (!resolved) {
        reject(flow);
        return unknown;
      }
      flow.proven &&= resolved.flow.proven;
      for (const [entry, item] of resolved.flow.values)
        flow.values.set(entry, item);
      for (const [region, item] of resolved.flow.heap)
        flow.heap.set(region, item);
      const item = resolved.exports.get(name);
      if (!item) {
        reject(flow);
        return unknown;
      }
      return item.kind === "function" ? { ...item, pure: true } : item;
    };
    for (const node of module.tree.body) {
      if (node.type !== "ImportDeclaration") continue;
      if (!node.specifiers.length) {
        const dependency = module.imports.get(node.source.value),
          resolved = dependency && visit(dependency);
        if (!resolved || !resolved.flow.proven) reject(flow);
        continue;
      }
      for (const specifier of node.specifiers) {
        const entry = declare(scope, specifier.local.name, false),
          name =
            specifier.type === "ImportDefaultSpecifier"
              ? "default"
              : specifier.imported?.name;
        if (node.source.value === "@vilox/test") {
          const allowed =
            specifier.type === "ImportSpecifier" &&
            [
              "test",
              "expect",
              "op",
              "beforeEach",
              "afterEach",
              "defineConfig",
            ].includes(name);
          if (!allowed) reject(flow);
          flow.values.set(entry, allowed ? { kind: "import", name } : unknown);
        } else
          flow.values.set(
            entry,
            name ? importValue(node.source.value, name) : reject(flow),
          );
      }
    }
    const imported = (node: SyntaxNode): string | undefined => {
      const entry = node?.type === "Identifier" && binding(scope, node.name),
        item = entry && flow.values.get(entry);
      return item && item.kind === "import" ? item.name : undefined;
    };
    for (const raw of module.tree.body) {
      let node = raw;
      if (node.type === "ImportDeclaration") continue;
      if (node.type === "ExportNamedDeclaration") {
        if (node.source) {
          for (const specifier of node.specifiers)
            exports.set(
              specifier.exported.name,
              importValue(node.source.value, specifier.local.name),
            );
          continue;
        }
        if (!node.declaration) {
          for (const specifier of node.specifiers) {
            const entry = binding(scope, specifier.local.name);
            exports.set(
              specifier.exported.name,
              entry ? (flow.values.get(entry) ?? reject(flow)) : reject(flow),
            );
          }
          continue;
        }
        node = node.declaration;
      }
      if (node.type === "FunctionDeclaration") {
        if (raw.type === "ExportNamedDeclaration") {
          const entry = binding(scope, node.id.name);
          exports.set(
            node.id.name,
            entry ? (flow.values.get(entry) ?? unknown) : unknown,
          );
        }
        continue;
      }
      if (node.type === "VariableDeclaration") {
        const effects = flow.effects;
        flow.effects = new Set();
        proof.declarations(node, scope, flow, true);
        if (flow.effects.size) reject(flow);
        flow.effects = new Set([...effects, ...flow.effects]);
        if (raw.type === "ExportNamedDeclaration")
          for (const declaration of node.declarations)
            for (const name of patternNames(declaration.id)) {
              const entry = binding(scope, name);
              exports.set(
                name,
                entry ? (flow.values.get(entry) ?? unknown) : unknown,
              );
            }
        continue;
      }
      if (node.type === "ExportDefaultDeclaration") {
        const declaration = node.declaration;
        if (
          [
            "FunctionDeclaration",
            "FunctionExpression",
            "ArrowFunctionExpression",
          ].includes(declaration.type)
        ) {
          const item: ProofValue = {
            kind: "function",
            node: declaration,
            scope,
          };
          if (declaration.id)
            flow.values.set(declare(scope, declaration.id.name, false), item);
          exports.set("default", item);
          continue;
        }
        const config =
          declaration.type === "CallExpression" &&
          imported(declaration.callee) === "defineConfig" &&
          declaration.arguments.length === 1
            ? declaration.arguments[0]
            : declaration;
        const item = proof.expression(config, scope, flow);
        if (item.kind !== "data" && item.kind !== "function") reject(flow);
        exports.set("default", item);
        continue;
      }
      if (
        node.type !== "ExpressionStatement" ||
        node.expression.type !== "CallExpression" ||
        node.expression.optional
      ) {
        reject(flow);
        continue;
      }
      const call = node.expression,
        name = imported(call.callee),
        hook =
          call.callee.type === "MemberExpression" &&
          imported(call.callee.object) === "test"
            ? staticProperty(call.callee)
            : name;
      if (hook === "beforeEach" || hook === "afterEach") {
        if (call.arguments.length !== 1) reject(flow);
        (hook === "beforeEach" ? before : after).push(call.arguments[0]);
        continue;
      }
      if (name !== "test") {
        reject(flow);
        continue;
      }
      const title = value(call.arguments[0], constants(scope, flow)),
        options = value(call.arguments[1], constants(scope, flow));
      if (
        typeof title !== "string" ||
        !options ||
        typeof options !== "object" ||
        Array.isArray(options) ||
        call.arguments.length !== 3
      ) {
        reject(flow);
        continue;
      }
      tests.push({
        title,
        options: options as Record<string, unknown>,
        callback: call.arguments[2],
      });
    }
    const setup = before.map((callback) => proof.analyze(callback)),
      cleanup = after.map((callback) => proof.analyze(callback));
    const hooksProven = [...setup, ...cleanup].every((result) => result.proven);
    const analysis: StaticAuthorAnalysis = {
      sourceHash: hash(sources.get(path) ?? ""),
      dependencyProof: flow.proven ? "sdk-only" : "unproven",
      tests: tests.map((test) => {
        const body = proof.analyze(test.callback),
          all = [...setup, body, ...cleanup];
        return {
          title: test.title,
          options: test.options,
          setup: setup.some((result) => result.calls > 0),
          cleanup: cleanup.some((result) => result.calls > 0),
          checks: all.reduce((sum, result) => sum + result.checks, 0),
          modelDependent: all.some((result) => result.modelDependent),
          dependencyProof:
            flow.proven && hooksProven && body.proven ? "sdk-only" : "unproven",
        };
      }),
    };
    const result = { scope, flow, exports, analysis };
    active.delete(path);
    completed.set(path, result);
    return result;
  };
  for (const path of modules.keys()) visit(path);
  return new Map(
    [...completed].map(([path, module]) => [path, module.analysis]),
  );
}
