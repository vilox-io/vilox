// Structural JSON validation for editor input. Engine owns rule semantics,
// execution constraints and the complete RPC admission decision.
export type SchemaStructure = boolean | {
  $ref?: string; type?: string | readonly string[]; const?: unknown; enum?: readonly unknown[];
  properties?: Readonly<Record<string, SchemaStructure>>; required?: readonly string[];
  additionalProperties?: SchemaStructure; propertyNames?: SchemaStructure;
  items?: SchemaStructure; allOf?: readonly SchemaStructure[]; anyOf?: readonly SchemaStructure[];
  oneOf?: readonly SchemaStructure[]; not?: SchemaStructure;
  if?: SchemaStructure; then?: SchemaStructure; else?: SchemaStructure;
  minLength?: number; maxLength?: number; pattern?: string;
  minimum?: number; maximum?: number; minItems?: number; maxItems?: number;
  minProperties?: number; maxProperties?: number;
};
const object = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);
function equal(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) return true;
  if (Array.isArray(left) && Array.isArray(right)) return left.length === right.length && left.every((value, i) => equal(value, right[i]));
  if (!object(left) || !object(right)) return false;
  const keys = Object.keys(left);
  return keys.length === Object.keys(right).length && keys.every(key => Object.hasOwn(right, key) && equal(left[key], right[key]));
}
export function matchesSchemaStructure(value: unknown, schema: SchemaStructure,
  definitions: Readonly<Record<string, SchemaStructure>>): boolean {
  if (typeof schema === "boolean") return schema;
  const match = (node: SchemaStructure) => matchesSchemaStructure(value, node, definitions);
  if (schema.$ref) {
    const name = schema.$ref.slice("#/$defs/".length);
    const target = Object.hasOwn(definitions, name) ? definitions[name] : undefined;
    if (target === undefined || !match(target)) return false;
  }
  const type = (name: string) => name === "null" ? value === null : name === "array" ? Array.isArray(value)
    : name === "object" ? object(value) : name === "integer" ? typeof value === "number" && Number.isInteger(value)
    : name === "number" ? typeof value === "number" && Number.isFinite(value) : typeof value === name;
  if (schema.type && !(typeof schema.type === "string" ? type(schema.type) : schema.type.some(type))) return false;
  if (Object.hasOwn(schema, "const") && !equal(value, schema.const) || schema.enum && !schema.enum.some(item => equal(value, item))) return false;
  if (schema.allOf && !schema.allOf.every(match) || schema.anyOf && !schema.anyOf.some(match)
      || schema.oneOf && schema.oneOf.filter(match).length !== 1 || schema.not !== undefined && match(schema.not)) return false;
  if (schema.if !== undefined && !match(match(schema.if) ? schema.then ?? true : schema.else ?? true)) return false;
  if (typeof value === "number" && (schema.minimum !== undefined && value < schema.minimum || schema.maximum !== undefined && value > schema.maximum)) return false;
  if (typeof value === "string") {
    const length = [...value].length;
    if (schema.minLength !== undefined && length < schema.minLength || schema.maxLength !== undefined && length > schema.maxLength
        || schema.pattern !== undefined && !new RegExp(schema.pattern, "u").test(value)) return false;
  }
  if (Array.isArray(value)) {
    if (schema.minItems !== undefined && value.length < schema.minItems || schema.maxItems !== undefined && value.length > schema.maxItems) return false;
    const items = schema.items;
    if (items !== undefined && !value.every(item => matchesSchemaStructure(item, items, definitions))) return false;
  }
  if (object(value)) {
    const keys = Object.keys(value);
    if (schema.required?.some(key => !Object.hasOwn(value, key)) || schema.minProperties !== undefined && keys.length < schema.minProperties
        || schema.maxProperties !== undefined && keys.length > schema.maxProperties) return false;
    for (const key of keys) {
      if (schema.propertyNames !== undefined && !matchesSchemaStructure(key, schema.propertyNames, definitions)) return false;
      const field = schema.properties && Object.hasOwn(schema.properties, key) ? schema.properties[key] : schema.additionalProperties;
      if (field !== undefined && !matchesSchemaStructure(value[key], field, definitions)) return false;
    }
  }
  return true;
}
