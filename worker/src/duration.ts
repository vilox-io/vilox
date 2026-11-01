export function duration(text: string): number {
  const m = /^(\d+)(ms|s|m)$/.exec(text);
  if (!m) throw new Error("Invalid duration");
  return Number(m[1]) * ({ ms: 1, s: 1000, m: 60000 }[m[2]] ?? 0);
}
