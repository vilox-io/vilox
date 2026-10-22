import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, parseInputs, flowDraftValues, FlowInputsEditor, caseArchiveBlob, downloadCaseArchive;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-case-inputs-"));
  const output = join(temporary, "cases.mjs");
  await build({ entryPoints: [resolve("src/features/Cases.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) { builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true })); } }] });
  ({ parseInputs, flowDraftValues, FlowInputsEditor, caseArchiveBlob, downloadCaseArchive } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const mock = { search: [{ id: "empty-search", action: "respond", status: 200, body: "[]" }] };
const archive = { archiveBase64: Buffer.from("PK\x03\x04exact-archive-bytes").toString("base64"), fileName: "search-vilox.zip", contentType: "application/zip" };

test("Flow inputs retain exact strings including blank values and reject other JSON kinds", () => {
  assert.deepEqual(parseInputs('{"query":"","unicode":" 搜索 ","count":"001"}'), { query: "", unicode: " 搜索 ", count: "001" });
  assert.deepEqual(parseInputs("{}"), {});
  for (const source of ["[]", "null", '"query"', '{"count":2}', '{"query":null}', '{"flag":true}', '{"nested":{}}', ""])
    assert.throws(() => parseInputs(source));
  assert.deepEqual(flowDraftValues('{"query":""}', JSON.stringify(mock)), { inputs: { query: "" }, mockScopes: mock });
});

test("the optional Flow parameter editor shows its actual values and becomes read-only offline", () => {
  const source = '{"query":""}';
  const html = renderToStaticMarkup(createElement(FlowInputsEditor, { source, online: true, change() {} }));
  assert.match(html, /Flow 输入参数/); assert.match(html, /空字符串会原样保留/); assert.match(html, /aria-label="Flow 输入参数 JSON"/);
  assert.ok(html.includes(source.replaceAll('"', "&quot;")));
  const offline = renderToStaticMarkup(createElement(FlowInputsEditor, { source, online: false, change() {} }));
  assert.match(offline, /<textarea[^>]*disabled=""/);
});

test("archive fields preserve exact bytes with application/zip and reject the obsolete source-only response", async () => {
  const blob = caseArchiveBlob(archive);
  assert.equal(blob.type, "application/zip");
  assert.deepEqual(Buffer.from(await blob.arrayBuffer()), Buffer.from(archive.archiveBase64, "base64"));
  for (const response of [{ source: "old source" }, { ...archive, contentType: "text/plain" }, { ...archive, fileName: "../escape.zip" }, { ...archive, archiveBase64: "" }])
    assert.throws(() => caseArchiveBlob(response), /ZIP/);
});

test("single ZIP download uses the returned filename and releases its object URL after the click", async () => {
  const originalDocument = globalThis.document, create = URL.createObjectURL, revoke = URL.revokeObjectURL;
  const history = [];
  const anchor = { href: "", download: "", click() { history.push(["click", this.href, this.download]); }, remove() { history.push(["remove"]); } };
  globalThis.document = { createElement(name) { assert.equal(name, "a"); return anchor; }, body: { appendChild(element) { assert.equal(element, anchor); history.push(["append"]); } } };
  URL.createObjectURL = (blob) => { assert.equal(blob.type, "application/zip"); history.push(["url"]); return "blob:case-export"; };
  URL.revokeObjectURL = (url) => history.push(["revoke", url]);
  try {
    await downloadCaseArchive(archive);
    assert.deepEqual(history, [["url"], ["append"], ["click", "blob:case-export", "search-vilox.zip"], ["remove"], ["revoke", "blob:case-export"]]);
    history.length = 0;
    anchor.click = () => { history.push(["click"]); throw new Error("download unavailable"); };
    await assert.rejects(downloadCaseArchive(archive), /download unavailable/);
    assert.deepEqual(history.at(-1), ["revoke", "blob:case-export"]);
  } finally {
    if (originalDocument === undefined) delete globalThis.document; else globalThis.document = originalDocument;
    URL.createObjectURL = create; URL.revokeObjectURL = revoke;
  }
});
