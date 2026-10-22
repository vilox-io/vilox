import { createHash } from "node:crypto";
import { lstat, readFile, readdir, realpath } from "node:fs/promises";
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from "node:path";

const format = "vilox-runtime-v1";
export interface RuntimeFile { path: string; size: number; sha256: string }
export interface RuntimeManifest {
  format: typeof format;
  version: string;
  protocolVersion: string;
  sdkHash: string;
  bootstrapFilesHash: string;
  sdkFiles: RuntimeFile[];
  bootstrapFiles: RuntimeFile[];
}
type Metadata = Record<string, unknown>;
const digest = (bytes: string | Buffer) => createHash("sha256").update(bytes).digest("hex");
const compare = (a: string, b: string) => Buffer.compare(Buffer.from(a), Buffer.from(b));
function invalid(): never { throw new Error("RUNTIME_MANIFEST_INVALID"); }
function portablePath(path: string) {
  if (!path || Buffer.from(path).toString("utf8") !== path || path.includes("\\") || /[\u0000-\u001f\u007f]/.test(path) ||
      path.split("/").some(part => !part || part === "." || part === "..")) invalid();
  return path;
}
function inside(root: string, path: string) {
  const rel = relative(root, path);
  if (!rel || isAbsolute(rel) || rel === ".." || rel.startsWith(".." + sep) || resolve(root, rel) !== path) invalid();
  return portablePath(rel.split(sep).join("/"));
}
async function plainPath(root: string, path: string, directory: boolean) {
  const rel = inside(root, path);
  let current = root;
  for (const part of rel.split("/")) {
    current = join(current, part);
    const s = await lstat(current);
    if (s.isSymbolicLink() || (!s.isFile() && !s.isDirectory())) invalid();
  }
  const s = await lstat(path);
  if (directory ? !s.isDirectory() : !s.isFile()) invalid();
}
async function metadata(root: string, directory: string): Promise<Metadata> {
  const path = join(directory, "package.json");
  await plainPath(root, path, false);
  const value: unknown = JSON.parse(await readFile(path, "utf8"));
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const meta = value as Metadata;
  for (const field of ["name", "version"])
    if (meta[field] !== undefined && typeof meta[field] !== "string") invalid();
  if (meta.peerDependenciesMeta !== undefined) {
    const peers = meta.peerDependenciesMeta;
    if (!peers || typeof peers !== "object" || Array.isArray(peers)) invalid();
    for (const peer of Object.values(peers))
      if (!peer || typeof peer !== "object" || Array.isArray(peer) ||
          ("optional" in peer && typeof peer.optional !== "boolean")) invalid();
  }
  return meta;
}
function dependencies(meta: Metadata) {
  const result = new Map<string, boolean>();
  for (const field of ["dependencies", "optionalDependencies", "peerDependencies"] as const) {
    const value = meta[field];
    if (value === undefined) continue;
    if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
    for (const [name, version] of Object.entries(value)) {
      if (!/^(?:@[a-zA-Z0-9._-]+\/)?[a-zA-Z0-9._-]+$/.test(name) || name.split("/").some(part => part === "." || part === "..") || typeof version !== "string" || !version) invalid();
      const peerMeta = meta.peerDependenciesMeta;
      const optionalPeer = field === "peerDependencies" && peerMeta && typeof peerMeta === "object" &&
        !Array.isArray(peerMeta) && (peerMeta as Record<string, { optional?: unknown }>)[name]?.optional === true;
      // Optional dependencies replace required dependency declarations in npm.
      if (field !== "peerDependencies" || !result.has(name))
        result.set(name, field === "optionalDependencies" || !!optionalPeer);
    }
  }
  return [...result].sort(([a], [b]) => compare(a, b));
}
async function resolveDependency(root: string, from: string, name: string, optional: boolean) {
  let current = from;
  for (;;) {
    if (basename(current) !== "node_modules") {
      const candidate = join(current, "node_modules", name);
      try {
        await plainPath(root, candidate, true);
        return candidate;
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
      }
    }
    if (current === root) break;
    current = dirname(current);
    if (current !== root) inside(root, current);
  }
  if (!optional) throw new Error("RUNTIME_DEPENDENCY_MISSING");
}
async function file(root: string, path: string): Promise<RuntimeFile> {
  await plainPath(root, path, false);
  const bytes = await readFile(path);
  return { path: inside(root, path), size: bytes.length, sha256: digest(bytes) };
}
async function walk(root: string, directory: string, select: (path: string) => boolean, skipModules: boolean, output: RuntimeFile[]) {
  await plainPath(root, directory, true);
  const entries = await readdir(directory, { withFileTypes: true, encoding: "buffer" });
  entries.sort((a, b) => Buffer.compare(a.name, b.name));
  for (const entry of entries) {
    const name = entry.name.toString("utf8");
    if (!Buffer.from(name).equals(entry.name)) invalid();
    const path = join(directory, name);
    inside(root, path);
    if (entry.isSymbolicLink() || (!entry.isDirectory() && !entry.isFile())) invalid();
    if (entry.isDirectory()) {
      if (!skipModules || name !== "node_modules") await walk(root, path, select, skipModules, output);
    } else if (select(inside(root, path))) output.push(await file(root, path));
  }
}
export function runtimeFilesHash(files: RuntimeFile[]) {
  return digest("vilox-runtime-files-v1\n" + files.map(f => `${f.path}\0${f.size}\0${f.sha256}\n`).join(""));
}
export function runtimeBootstrapHash(filesHash: string, nodeHash: string) {
  return digest(`vilox-runtime-bootstrap-v1\n${filesHash}\n${nodeHash}\n`);
}
async function sdkFiles(root: string) {
  const files = [await file(root, join(root, "package.json"))];
  await walk(root, join(root, "dist"), path => /\.(?:js|json)$/.test(path) &&
    path !== "dist/runner.js" && path !== "dist/runtime.json", false, files);
  files.sort((a, b) => compare(a.path, b.path));
  if (!files.some(f => f.path === "dist/index.js")) invalid();
  return files;
}
async function bootstrapFiles(root: string, sdk: RuntimeFile[]) {
  const files = [...sdk, await file(root, join(root, "dist", "runner.js"))];
  const visited = new Set<string>();
  const visit = async (directory: string, meta: Metadata) => {
    for (const [name, optional] of dependencies(meta)) {
      const dep = await resolveDependency(root, directory, name, optional);
      if (!dep || visited.has(dep)) continue;
      visited.add(dep);
      const depMeta = await metadata(root, dep);
      await walk(root, dep, () => true, true, files);
      await visit(dep, depMeta);
    }
  };
  await visit(root, await metadata(root, root));
  files.sort((a, b) => compare(a.path, b.path));
  return files;
}
export async function createRuntimeManifest(packageRoot: string, protocolVersion: string): Promise<RuntimeManifest> {
  const root = await realpath(packageRoot);
  const meta = await metadata(root, root);
  if (meta.name !== "@vilox/wright" || typeof meta.version !== "string" || !meta.version || !protocolVersion) invalid();
  const sdk = await sdkFiles(root);
  const bootstrap = await bootstrapFiles(root, sdk);
  return { format, version: meta.version, protocolVersion, sdkHash: runtimeFilesHash(sdk),
    bootstrapFilesHash: runtimeFilesHash(bootstrap), sdkFiles: sdk, bootstrapFiles: bootstrap };
}
function claimedFiles(value: unknown): RuntimeFile[] {
  if (!Array.isArray(value) || !value.length) invalid();
  let previous = "";
  return value.map(f => {
    if (!f || typeof f !== "object" || Object.keys(f).sort().join(",") !== "path,sha256,size" ||
        typeof f.path !== "string" || !Number.isSafeInteger(f.size) || f.size < 0 ||
        typeof f.sha256 !== "string" || !/^[a-f0-9]{64}$/.test(f.sha256)) invalid();
    portablePath(f.path);
    if (previous && compare(previous, f.path) >= 0) invalid();
    previous = f.path;
    return f as RuntimeFile;
  });
}
function sameFiles(actual: RuntimeFile[], claimed: RuntimeFile[]) {
  return actual.length === claimed.length && actual.every((f, i) =>
    f.path === claimed[i].path && f.size === claimed[i].size && f.sha256 === claimed[i].sha256);
}
export async function verifyRuntimeManifest(packageRoot: string, includeDependencies = true) {
  const root = await realpath(packageRoot);
  const path = join(root, "dist", "runtime.json");
  await plainPath(root, path, false);
  const manifest = JSON.parse(await readFile(path, "utf8")) as RuntimeManifest;
  if (!manifest || Object.keys(manifest).sort().join(",") !== "bootstrapFiles,bootstrapFilesHash,format,protocolVersion,sdkFiles,sdkHash,version" ||
      manifest.format !== format || typeof manifest.version !== "string" || !manifest.version ||
      typeof manifest.protocolVersion !== "string" || !manifest.protocolVersion ||
      !/^[a-f0-9]{64}$/.test(manifest.sdkHash) || !/^[a-f0-9]{64}$/.test(manifest.bootstrapFilesHash)) invalid();
  const meta = await metadata(root, root);
  if (meta.name !== "@vilox/wright" || meta.version !== manifest.version) invalid();
  const claimedSDK = claimedFiles(manifest.sdkFiles);
  const sdk = await sdkFiles(root);
  if (!sameFiles(sdk, claimedSDK) || runtimeFilesHash(sdk) !== manifest.sdkHash)
    throw new Error("SDK_RUNTIME_HASH_MISMATCH");
  if (includeDependencies) {
    const claimedBootstrap = claimedFiles(manifest.bootstrapFiles);
    const bootstrap = await bootstrapFiles(root, sdk);
    if (!sameFiles(bootstrap, claimedBootstrap) || runtimeFilesHash(bootstrap) !== manifest.bootstrapFilesHash)
      throw new Error("BOOTSTRAP_RUNTIME_HASH_MISMATCH");
  }
  return manifest;
}
