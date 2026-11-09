class JSONNumber {
  constructor(readonly source: string) {}
}

// Reviver source is required: parsing a rounded number and later formatting it
// cannot reconstruct the original numeric literal from decoder evidence.
export function parseLosslessJSON(text: string): unknown {
  return JSON.parse(
    text,
    (_key: string, value: unknown, context?: { source?: string }) => {
      if (typeof value !== "number") return value;
      const source = context?.source;
      if (!source) throw new Error("LOSSLESS_JSON_SOURCE_UNAVAILABLE");
      if (
        !Number.isFinite(value) ||
        (Number.isInteger(value) && !Number.isSafeInteger(value)) ||
        JSON.stringify(value) !== source
      )
        return new JSONNumber(source);
      return value;
    },
  );
}

// Render numeric literals as numbers, including their exact spelling. Quoting
// them or serializing the wrapper object would change the evidence's JSON type.
export function formatLosslessJSON(value: unknown, depth = 0): string {
  if (value instanceof JSONNumber) return value.source;
  const indent = "  ".repeat(depth),
    childIndent = indent + "  ";
  if (Array.isArray(value)) {
    if (!value.length) return "[]";
    return (
      "[\n" +
      value
        .map((item) => childIndent + formatLosslessJSON(item, depth + 1))
        .join(",\n") +
      "\n" +
      indent +
      "]"
    );
  }
  if (value !== null && typeof value === "object") {
    const entries = Object.entries(value);
    if (!entries.length) return "{}";
    return (
      "{\n" +
      entries
        .map(
          ([key, item]) =>
            childIndent +
            JSON.stringify(key) +
            ": " +
            formatLosslessJSON(item, depth + 1),
        )
        .join(",\n") +
      "\n" +
      indent +
      "}"
    );
  }
  const encoded = JSON.stringify(value);
  if (encoded === undefined) throw new Error("LOSSLESS_JSON_VALUE_INVALID");
  return encoded;
}
