import { compare } from "odiff-bin";
import looksSame from "looks-same";
import { pathToFileURL } from "node:url";
export async function visual(
  a: string,
  b: string,
  comparator: "odiff" | "looks-same" = "odiff",
) {
  if (comparator === "looks-same") {
    const result = await looksSame(a, b, { strict: true });
    return { valid: true, equal: result.equal, comparator };
  }
  const result = await compare(a, b, a + ".diff.png", {
    threshold: 0,
    antialiasing: false,
  });
  return { valid: true, equal: result.match, comparator };
}
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  visual(process.argv[2], process.argv[3])
    .then((v) => console.log(JSON.stringify(v)))
    .catch(() => {
      console.log(JSON.stringify({ valid: false, equal: false }));
      process.exitCode = 1;
    });
}
