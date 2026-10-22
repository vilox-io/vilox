// Editor values must survive the browser's JSON round trip without turning
// large integers into rounded numbers or non-finite numbers into null.
export function parseEditorJSON(source: string, numberError = "数值超出 JavaScript 精确范围，当前编辑器拒绝舍入；请保留字段原始类型。"): unknown {
  return JSON.parse(source, (_key, item: unknown, context?: { source?: string }) => {
    const token = context?.source;
    const digits = token && /^-?\d+$/.test(token) ? token.replace(/^-/, "") : "";
    if (typeof item === "number" && (!Number.isFinite(item) || (Number.isInteger(item) && !Number.isSafeInteger(item)) ||
        digits.length > 16 || (digits.length === 16 && digits > "9007199254740991")))
      throw new Error(numberError);
    return item;
  });
}
