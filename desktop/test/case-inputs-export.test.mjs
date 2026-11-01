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
let temporary, CaseEditor, caseSaveParams, caseArchiveBlob, downloadCaseArchive;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-case-inputs-"));
  const output = join(temporary, "cases.mjs");
  await build({ entryPoints: [resolve("src/features/Cases.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    plugins: [{ name: "shared-react", setup(builder) { builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true })); } }] });
  ({ CaseEditor, caseSaveParams, caseArchiveBlob, downloadCaseArchive } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });

const mock = { search: [{ id: "empty-search", action: "respond", status: 200, body: "[]" }] };
const archive = { archiveBase64: Buffer.from("PK\x03\x04exact-archive-bytes").toString("base64"), fileName: "search-vilox.zip", contentType: "application/zip" };

test("the author editor presents real TypeScript and saves exact source with Mock scopes", () => {
 const source = "import {test} from '@vilox/test';test('new',{requires:{}},async()=>{});";
 const params = caseSaveParams({caseId:"",title:"New",source,sourceKind:"typescript"},{mockScopes:mock});
 assert.deepEqual(params,{title:"New",source,sourceKind:"typescript",mockScopes:mock});
 assert.equal(Object.hasOwn(params,"inputs"),false);
 const html=renderToStaticMarkup(createElement(CaseEditor,{workspace:"w",devices:[],drafts:[],versions:[],online:true,perform:async fn=>fn(),asOf:"0",openRun(){},openReport(){}}));
 assert.match(html,/TypeScript 源码/);assert.match(html,/@vilox\/test/);assert.doesNotMatch(html,/Flow 输入参数|Flow 源码/);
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
