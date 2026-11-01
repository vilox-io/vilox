import { registerHooks } from "node:module";
export const authorRuntimeSpecifier = "vilox:author-runtime";
// Collection and each fresh attempt isolate share the installed SDK identity.
registerHooks({ resolve(specifier, context, nextResolve) {
  if (specifier === authorRuntimeSpecifier)
    return { url: new URL("index.js", import.meta.url).href, shortCircuit: true };
  return nextResolve(specifier, context);
} });
