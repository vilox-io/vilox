// Node 24 preserves the original numeric token in the reviver context. Never
// publish a rounded integer as an identity, counter or ProtoJSON field value.
export function checkedJSONValue(_key: string, value: unknown, context?: { source?: string }): unknown {
  const source = context?.source;
  const integer = source && /^-?\d+$/.test(source) ? source.replace(/^-/, "") : "";
  const unsafeLiteral = integer.length > 16 || (integer.length === 16 && integer > "9007199254740991");
  if (typeof value === "number" && (unsafeLiteral ||
      !Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value)))) {
    const error = new Error("UNSAFE_JSON_INTEGER");
    error.name = "UnsafeJSONInteger";
    throw error;
  }
  return value;
}

export function parseJSON(text: string): unknown {
  return JSON.parse(text, checkedJSONValue);
}
