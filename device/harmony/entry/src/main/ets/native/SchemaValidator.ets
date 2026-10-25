interface Schema {
  $ref?: string;
  const?: Object;
  pattern?: string;
  type?: string;
  properties?: Record<string, Schema>;
  required?: Array<string>;
  additionalProperties?: boolean | Schema;
  items?: Schema;
  enum?: Array<string>;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  oneOf?: Array<Schema>;
  anyOf?: Array<Schema>;
  allOf?: Array<Schema>;
  if?: Schema;
  then?: Schema;
  else?: Schema;
  not?: Schema;
  uniqueItems?: boolean;
  minProperties?: number;
  minLength?: number;
  minItems?: number;
  maxItems?: number;
}
interface SchemaDocument { $defs: Record<string, Schema>; }

/** Reads the canonical generated schema asset. Unknown receiver fields fail before execution admission. */
export class SchemaValidator {
  private definitions: Record<string, Schema>;
  private operations: Record<string, Schema>;
  constructor(source: string) {
    const document = JSON.parse(source) as Record<string, Object>;
    this.definitions = document['$defs'] as Record<string, Schema>;
    this.operations = document['x-input-operations'] as Record<string, Schema>;
  }
  validate(name: string, value: Object): void {
    const definition = name.startsWith('input:') ? this.operations[name.substring(6)] : this.definitions[name];
    if (!definition) { throw new Error('unknown protocol schema'); }
    this.node(definition, value, 0);
  }
  private node(schema: Schema, value: Object, depth: number): void {
    if (depth > 64) { throw new Error('protocol nesting budget'); }
    if (schema.$ref) {
      const name = schema.$ref.substring(schema.$ref.lastIndexOf('/') + 1);
      const definition = this.definitions[name];
      if (!definition) { throw new Error('unknown schema reference'); }
      this.node(definition, value, depth + 1);
      return;
    }
    if (schema.oneOf) {
      let matches = 0;
      for (const variant of schema.oneOf) { try { this.node(variant, value, depth + 1); matches++; } catch (e) {} }
      if (matches !== 1) { throw new Error('protocol variant mismatch'); }
    }
    if (schema.allOf) { for (const part of schema.allOf) { this.node(part, value, depth + 1); } }
    if (schema.anyOf && !schema.anyOf.some((part: Schema): boolean => this.matches(part, value, depth + 1))) { throw new Error('protocol union mismatch'); }
    if (schema.not && this.matches(schema.not, value, depth + 1)) { throw new Error('protocol excluded value'); }
    if (schema.if) {
      const branch = this.matches(schema.if, value, depth + 1) ? schema.then : schema.else;
      if (branch) { this.node(branch, value, depth + 1); }
    }
    if (schema.const !== undefined && JSON.stringify(value) !== JSON.stringify(schema.const)) { throw new Error('protocol constant mismatch'); }
    if (schema.enum && !schema.enum.some((item: string): boolean => item === value)) { throw new Error('unknown protocol enum'); }
    if (schema.required) {
      if (typeof value !== 'object' || value === null || Array.isArray(value)) { throw new Error('protocol object required'); }
      for (const required of schema.required) { if (!Object.keys(value).includes(required)) { throw new Error('protocol field missing'); } }
    }
    if (schema.type === 'object' || (schema.type === undefined && schema.properties && typeof value === 'object' && value !== null && !Array.isArray(value))) {
      if (typeof value !== 'object' || value === null || Array.isArray(value)) { throw new Error('protocol object required'); }
      const object = value as Record<string, Object>;
      if (schema.minProperties !== undefined && Object.keys(object).length < schema.minProperties) { throw new Error('protocol empty object'); }
      const properties = schema.properties || {} as Record<string, Schema>;
      for (const required of schema.required || []) {
        if (!Object.keys(object).includes(required)) { throw new Error('protocol required field missing'); }
      }
      for (const name of Object.keys(object)) {
        const field = properties[name];
        if (field) { this.node(field, object[name], depth + 1); }
        else if (schema.additionalProperties === false) { throw new Error('unknown protocol field'); }
        else if (typeof schema.additionalProperties === 'object') { this.node(schema.additionalProperties as Schema, object[name], depth + 1); }
      }
    } else if (schema.type === 'array') {
      if (!Array.isArray(value) || !schema.items) { throw new Error('protocol array required'); }
      const array = value as Array<Object>;
      if (schema.minItems !== undefined && array.length < schema.minItems || schema.maxItems !== undefined && array.length > schema.maxItems) { throw new Error('protocol array count'); }
      for (const item of value as Array<Object>) { this.node(schema.items, item, depth + 1); }
      if (schema.uniqueItems && new Set(array.map((item: Object): string => JSON.stringify(item))).size !== array.length) { throw new Error('protocol duplicate item'); }
    } else if (schema.type === 'string') {
      if (typeof value !== 'string') { throw new Error('protocol string required'); }
      const text = value as string;
      if (schema.minLength !== undefined && Array.from(text).length < schema.minLength) { throw new Error('protocol string required'); }
      if (schema.maxLength !== undefined && Array.from(text).length > schema.maxLength) { throw new Error('protocol string budget'); }
      if (schema.pattern !== undefined && !new RegExp(schema.pattern).test(text)) { throw new Error('protocol string value invalid'); }
    } else if (schema.type === 'boolean') {
      if (typeof value !== 'boolean') { throw new Error('protocol boolean required'); }
    } else if (schema.type === 'integer' || schema.type === 'number') {
      if (typeof value !== 'number' || !Number.isFinite(value) || schema.type === 'integer' && !Number.isSafeInteger(value)) { throw new Error('protocol number required'); }
      const number = value as number;
      if (schema.minimum !== undefined && number < schema.minimum || schema.maximum !== undefined && number > schema.maximum) { throw new Error('protocol number range'); }
    }
  }
  private matches(schema: Schema, value: Object, depth: number): boolean {
    try { this.node(schema, value, depth); return true; } catch (error) { return false; }
  }
}
